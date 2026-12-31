package main

import (
	"testing"

	"event-link-guard/internal/communityshare"
)

func TestStillShareableChecksCurrentOperatorAndExactHints(t *testing.T) {
	channels := map[string]bool{shareTestChannel: true}
	operators := testOperators(t)
	hints := testRoleHints(t)
	e := eventMessage(shareURL)
	jobs, _ := communityShareJobs(e, shareTestGuild, channels, operators, hints)
	if len(jobs) != 1 {
		t.Fatal("missing test job")
	}
	j := jobs[0]
	e.GuildID = "" // GET message may omit guild_id
	if !stillShareable(e.Message, j, shareTestGuild, channels, operators, hints) {
		t.Fatal("original authorized message should be revalidated")
	}
	e.Content = "withdrawn"
	if stillShareable(e.Message, j, shareTestGuild, channels, operators, hints) {
		t.Fatal("removed URL still shareable")
	}
	e = eventMessage(shareURL)
	e.MentionRoles = nil
	if stillShareable(e.Message, j, shareTestGuild, channels, operators, hints) {
		t.Fatal("changed classification hints acted on")
	}
	e = eventMessage(shareURL)
	e.Author.ID = "45678901234567890"
	if stillShareable(e.Message, j, shareTestGuild, channels, operators, hints) {
		t.Fatal("unapproved author still shareable")
	}
	if stillShareable(nil, j, shareTestGuild, channels, operators, hints) {
		t.Fatal("missing message still shareable")
	}
}

func TestDeliveryMetricsCountsOutcomes(t *testing.T) {
	var m deliveryMetrics
	m.record(communityshare.DeliveryResult{Outcome: "accepted", Attempts: 2})
	m.record(communityshare.DeliveryResult{Outcome: "rejected", Attempts: 1})
	m.record(communityshare.DeliveryResult{Outcome: "retry_exhausted", Attempts: 3})
	m.record(communityshare.DeliveryResult{Outcome: "source_changed_or_unavailable"})
	if m.accepted.Load() != 1 || m.rejected.Load() != 1 || m.abandoned.Load() != 1 ||
		m.unavailable.Load() != 1 || m.retries.Load() != 3 {
		t.Fatal("wrong aggregate outcomes")
	}
}
