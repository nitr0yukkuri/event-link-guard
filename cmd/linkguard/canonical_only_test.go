package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

const testBotID = "10000000000000006"

func canonicalOnlyEnv() map[string]string {
	return map[string]string{
		"CANONICAL_SHARE_ONLY": "true", "CANONICAL_SHARE_ENABLED": "true", "ACK_OPERATOR_ONLY_SHARING": "true",
		"CANONICAL_SHARE_DISCORD_TOKEN": "synthetic-bot-token", "CANONICAL_SHARE_GUILD_ID": guildID, "CANONICAL_SHARE_BOT_ID": testBotID,
		"CANONICAL_SHARE_URL": "https://ingress.example.org/share", "CANONICAL_SHARE_TOKEN": secret,
		"CANONICAL_SHARE_CHANNEL_IDS": channelID, "CANONICAL_SHARE_OPERATOR_IDS": operatorID,
	}
}

func TestCanonicalOnlyIsExplicit(t *testing.T) {
	for _, tc := range []struct {
		flag             string
		enabled, invalid bool
	}{{"", false, false}, {"false", false, false}, {"true", true, false}, {"TRUE", false, true}, {"yes", false, true}} {
		enabled, err := canonicalOnlyRequested(func(_ string) string { return tc.flag })
		if enabled != tc.enabled || (err != nil) != tc.invalid {
			t.Errorf("flag %q: unexpected result", tc.flag)
		}
	}
}

func TestCanonicalOnlyConfigDoesNotReadModerationCredentials(t *testing.T) {
	e := canonicalOnlyEnv()
	cfg, err := loadCanonicalOnlyConfig(func(k string) string {
		switch k {
		case "GOOGLE_API_KEY", "ACK_URL_SHARING", "DISCORD_TOKEN", "DISCORD_GUILD_ID", "DISCORD_LOG_CHANNEL_ID", "DISCORD_CHANNEL_IDS", "SPAM_CHANNEL_IDS":
			t.Fatalf("isolated mode read unrelated setting %q", k)
		}
		return e[k]
	})
	if err != nil || cfg.share.client == nil || cfg.botID != testBotID || cfg.guild != guildID || !cfg.share.channels[channelID] || !cfg.share.operators[operatorID] {
		t.Fatalf("isolated config failed: %v", err)
	}
}

func TestCanonicalOnlyConfigRejectsMissingOrConflictingSettings(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"disabled mode", "CANONICAL_SHARE_ONLY", "false"},
		{"disabled bridge", "CANONICAL_SHARE_ENABLED", "false"},
		{"legacy conflict", "COMMUNITY_SHARE_ENABLED", "true"},
		{"moderation conflict", "ENFORCE", "true"},
		{"spam conflict", "SPAM_ENFORCE", "true"},
		{"no notice ack", "ACK_OPERATOR_ONLY_SHARING", ""},
		{"no Discord token", "CANONICAL_SHARE_DISCORD_TOKEN", ""},
		{"missing bot identity", "CANONICAL_SHARE_BOT_ID", ""},
		{"invalid guild", "CANONICAL_SHARE_GUILD_ID", "bad"},
		{"missing channel", "CANONICAL_SHARE_CHANNEL_IDS", ""},
		{"missing operator", "CANONICAL_SHARE_OPERATOR_IDS", ""},
		{"bot as operator", "CANONICAL_SHARE_OPERATOR_IDS", testBotID},
		{"missing ingress bearer", "CANONICAL_SHARE_TOKEN", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := canonicalOnlyEnv()
			e[tc.key] = tc.value
			cfg, err := loadCanonicalOnlyConfig(func(k string) string { return e[k] })
			if err == nil || cfg.share.client != nil {
				t.Fatal("invalid isolated configuration accepted")
			}
		})
	}
}

func TestCanonicalOnlyReadyIdentityAndMessageEligibility(t *testing.T) {
	e := canonicalOnlyEnv()
	cfg, err := loadCanonicalOnlyConfig(func(k string) string { return e[k] })
	if err != nil {
		t.Fatal(err)
	}
	if canonicalReadyMatches(cfg, nil) || canonicalReadyMatches(cfg, &discordgo.Ready{}) || canonicalReadyMatches(cfg, &discordgo.Ready{User: &discordgo.User{ID: otherID}}) || !canonicalReadyMatches(cfg, &discordgo.Ready{User: &discordgo.User{ID: testBotID}}) {
		t.Fatal("bad Ready identity check")
	}
	for _, tc := range []struct {
		name    string
		ready   bool
		change  func(*discordgo.Message)
		allowed bool
	}{
		{"explicit mention", true, func(_ *discordgo.Message) {}, true},
		{"nickname mention", true, func(m *discordgo.Message) { m.Content = "<@!" + testBotID + "> " + publicURL }, true},
		{"not Ready", false, func(_ *discordgo.Message) {}, false},
		{"no literal mention", true, func(m *discordgo.Message) { m.Content = publicURL }, false},
		{"lookalike only", true, func(m *discordgo.Message) { m.Mentions = nil }, false},
		{"other bot mentioned", true, func(m *discordgo.Message) { m.Mentions = []*discordgo.User{{ID: otherID}} }, false},
		{"other guild", true, func(m *discordgo.Message) { m.GuildID = otherID }, false},
		{"other channel", true, func(m *discordgo.Message) { m.ChannelID = otherID }, false},
		{"nonoperator", true, func(m *discordgo.Message) { m.Author.ID = otherID }, false},
		{"bot author", true, func(m *discordgo.Message) { m.Author.Bot = true }, false},
		{"webhook", true, func(m *discordgo.Message) { m.WebhookID = otherID }, false},
		{"ambiguous URL", true, func(m *discordgo.Message) { m.Content += " https://event.example.org/another" }, false},
		{"nested URL", true, func(m *discordgo.Message) {
			m.Content = "<@" + testBotID + "> https://event.example.orghttps://event.example.org/1"
		}, false},
		{"private URL", true, func(m *discordgo.Message) { m.Content += "?token=private" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &discordgo.Message{GuildID: guildID, ChannelID: channelID, Author: &discordgo.User{ID: operatorID}, Content: "<@" + testBotID + "> " + publicURL, Mentions: []*discordgo.User{{ID: testBotID, Bot: true}}, Type: discordgo.MessageTypeDefault}
			tc.change(m)
			j, ok := canonicalOnlyJob(cfg, tc.ready, m)
			if ok != tc.allowed {
				t.Fatal("unexpected eligibility")
			}
			if ok && (j.channel != channelID || j.url != publicURL) {
				t.Fatal("wrong envelope; mention or message data must not be sent")
			}
		})
	}
	if _, ok := canonicalOnlyJob(cfg, true, nil); ok {
		t.Fatal("nil message accepted")
	}
}

func TestCanonicalStartupWatchdogNeverWaitsForBlockedOpen(t *testing.T) {
	started, release, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	begin := time.Now()
	err := waitCanonicalOperation(context.Background(), 20*time.Millisecond, func() error {
		close(started)
		<-release
		close(exited)
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > time.Second {
		t.Fatalf("blocked startup did not return promptly: %v", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("operation never started")
	}
	select {
	case <-exited:
		t.Fatal("operation was not actually blocked")
	default:
	}
}

func TestCanonicalStartupWatchdogCancelsAndPropagatesCompletion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go func() { <-started; cancel() }()
	err := waitCanonicalOperation(ctx, time.Second, func() error { close(started); <-release; return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("startup cancellation not propagated: %v", err)
	}
	if err := waitCanonicalOperation(ctx, time.Second, func() error { t.Fatal("canceled operation started"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled operation accepted")
	}
	if err := waitCanonicalOperation(context.Background(), time.Second, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	expected := errors.New("synthetic startup error")
	if err := waitCanonicalOperation(context.Background(), time.Second, func() error { return expected }); err != expected {
		t.Fatalf("operation error lost: %v", err)
	}
}
