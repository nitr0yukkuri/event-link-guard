package main

import (
	"reflect"
	"testing"

	"event-link-guard/internal/communityshare"
	"github.com/bwmarrin/discordgo"
)

const (
	shareTestGuild   = "12345678901234567"
	shareTestChannel = "23456789012345678"
	shareOperator    = "34567890123456789"
	shareRole        = "123456789012345670"
	shareRegion      = "123456789012345671"
	shareURL         = "https://events.example.org/123"
)

func testRoleHints(t *testing.T) *communityshare.RoleHintMapping {
	t.Helper()
	m, err := communityshare.ConfigureRoleHints(true, true, true, `{"123456789012345670":"topic:infrastructure","123456789012345671":"region:kansai"}`)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func testOperators(t *testing.T) *communityshare.OperatorAllowlist {
	t.Helper()
	o, err := communityshare.ConfigureOperators(true, shareOperator)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func eventMessage(content string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{
		ID:           "raw-message-id",
		GuildID:      shareTestGuild,
		ChannelID:    shareTestChannel,
		Author:       &discordgo.User{ID: shareOperator},
		Content:      content,
		MentionRoles: []string{shareRole, shareRegion, shareRole},
	}}
}

func TestCommunityShareJobsRoleHintBoundaries(t *testing.T) {
	channels := map[string]bool{shareTestChannel: true}
	m := testRoleHints(t)
	operators := testOperators(t)
	want := []shareJob{{channel: shareTestChannel, url: shareURL, hints: []string{"region:kansai", "topic:infrastructure"}}}
	event := eventMessage("comment " + shareURL)
	jobs, tooMany := communityShareJobs(event, shareTestGuild, channels, operators, m)
	if !reflect.DeepEqual(jobs, want) || tooMany {
		t.Fatalf("got %v, tooMany %v; want %v", jobs, tooMany, want)
	}

	// Disabled opt-in and member roles are not hints; only actual mentions are.
	event.MentionRoles = nil
	event.Member = &discordgo.Member{Roles: []string{shareRole, shareRegion}}
	event.Content = "<@&" + shareRole + "> " + shareURL
	jobs, tooMany = communityShareJobs(event, shareTestGuild, channels, operators, m)
	if len(jobs) != 1 || len(jobs[0].hints) != 0 || tooMany {
		t.Fatal("member roles or raw role text unexpectedly generated a hint")
	}
	jobs, _ = communityShareJobs(eventMessage(shareURL), shareTestGuild, channels, operators, nil)
	if len(jobs) != 1 || len(jobs[0].hints) != 0 {
		t.Fatal("disabled hint configuration unexpectedly generated a hint")
	}

	// Count every explicit link before the URL safety gate. The rejected
	// link does not go to the ingress and the accepted link has no hint.
	for _, second := range []string{"https://events.example.org/456", "http://events.example.org/789", "https://events.example.org/private/file", "https://events.example.org/101?token=SECRET"} {
		jobs, tooMany = communityShareJobs(eventMessage(shareURL+" "+second), shareTestGuild, channels, operators, m)
		if tooMany || len(jobs) == 0 {
			t.Fatalf("expected accepted public share for %q", second)
		}
		for _, j := range jobs {
			if len(j.hints) != 0 {
				t.Fatal("ambiguous URL message generated hints")
			}
		}
	}
	jobs, _ = communityShareJobs(eventMessage("https://events.example.org/123?token=SECRET"), shareTestGuild, channels, operators, m)
	if len(jobs) != 0 {
		t.Fatal("private URL escaped filter")
	}
	jobs, tooMany = communityShareJobs(eventMessage(shareURL+" https://events.example.org/1 https://events.example.org/2 https://events.example.org/3 https://events.example.org/4 https://events.example.org/5"), shareTestGuild, channels, operators, m)
	if len(jobs) != 0 || !tooMany {
		t.Fatal("URL limit not enforced")
	}
}

func TestCommunityShareJobsScope(t *testing.T) {
	m := testRoleHints(t)
	operators := testOperators(t)
	channels := map[string]bool{shareTestChannel: true}
	for _, edit := range []func(*discordgo.MessageCreate){
		func(e *discordgo.MessageCreate) { e.GuildID = "different-guild" },
		func(e *discordgo.MessageCreate) { e.ChannelID = "different-channel" },
		func(e *discordgo.MessageCreate) { e.Author = nil },
		func(e *discordgo.MessageCreate) { e.Author.ID = "45678901234567890" },
		func(e *discordgo.MessageCreate) { e.Author.ID = "" },
		func(e *discordgo.MessageCreate) { e.Author.Bot = true },
		func(e *discordgo.MessageCreate) { e.Author.System = true },
		func(e *discordgo.MessageCreate) { e.WebhookID = "webhook" },
		func(e *discordgo.MessageCreate) { e.Type = discordgo.MessageTypeReply },
		func(e *discordgo.MessageCreate) { e.Message = nil },
	} {
		event := eventMessage(shareURL)
		edit(event)
		if jobs, tooMany := communityShareJobs(event, shareTestGuild, channels, operators, m); len(jobs) != 0 || tooMany {
			t.Fatal("an excluded event created a share job")
		}
	}
}

func TestCommunityShareJobsOperatorOnlyEvenWithoutHints(t *testing.T) {
	channels := map[string]bool{shareTestChannel: true}
	o := testOperators(t)
	for _, m := range []*communityshare.RoleHintMapping{nil, testRoleHints(t)} {
		for _, authorID := range []string{"45678901234567890", "", shareRole} {
			// Matching operator IDs in mentions or member roles must not authorize
			// the sender; only actual MessageCreate.Author.ID is checked.
			e := eventMessage(shareURL)
			e.Author.ID = authorID
			e.MentionRoles = []string{shareOperator, shareRegion}
			e.Member = &discordgo.Member{Roles: []string{shareOperator}}
			if jobs, tooMany := communityShareJobs(e, shareTestGuild, channels, o, m); len(jobs) != 0 || tooMany {
				t.Fatal("non-operator URL produced a share job")
			}
		}
		if jobs, tooMany := communityShareJobs(eventMessage(shareURL), shareTestGuild, channels, nil, m); len(jobs) != 0 || tooMany {
			t.Fatal("missing operator allowlist did not fail closed")
		}
		if jobs, tooMany := communityShareJobs(eventMessage(shareURL), shareTestGuild, channels, o, m); len(jobs) != 1 || tooMany {
			t.Fatal("explicitly authorized operator did not produce share job")
		}
	}
}
