package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"event-link-guard/internal/communityshare"
)

func TestStartupRoleHintsFailClosedAndKeepURLSharing(t *testing.T) {
	const valid = `{"123456789012345670":"topic:infrastructure"}`
	// The actual startup helper is called before constructing the moderation
	// workers. Invalid optional settings must yield a nil mapper, not an exit.
	for _, tc := range []struct {
		name, enabled, ack, mapping string
		wantHint, wantWarning       bool
	}{
		{"disabled ignores stale settings", "false", "false", "private-invalid", false, false},
		{"missing acknowledgement", "true", "", valid, false, true},
		{"missing mapping", "true", "true", "", false, true},
		{"malformed mapping", "true", "true", "private-invalid-123456789012345670", false, true},
		{"unknown facet", "true", "true", `{"123456789012345670":"private-invalid"}`, false, true},
		{"valid mapping", "true", "true", valid, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{
				"COMMUNITY_SHARE_ROLE_HINTS_ENABLED": tc.enabled,
				"ACK_COMMUNITY_ROLE_HINTS":           tc.ack,
				"COMMUNITY_SHARE_ROLE_HINTS":         tc.mapping,
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			hints := startupRoleHints(true, func(key string) string { return env[key] }, logger)
			if (hints != nil) != tc.wantHint {
				t.Fatal("unexpected optional hint state")
			}
			warning := strings.Contains(logs.String(), "community role hints disabled: invalid configuration")
			if warning != tc.wantWarning {
				t.Fatalf("unexpected warning flag: %v", warning)
			}
			if strings.Contains(logs.String(), shareRole) || strings.Contains(logs.String(), "private-invalid") {
				t.Fatal("configuration leaked in startup log")
			}
			// Even with invalid hint configuration, an authorized operator's URL
			// continues down the normal share bridge; the optional hint is absent.
			jobs, tooMany := communityShareJobs(eventMessage(shareURL), shareTestGuild, map[string]bool{shareTestChannel: true}, testOperators(t), hints)
			if tooMany || len(jobs) != 1 || jobs[0].url != shareURL || (len(jobs[0].hints) > 0) != tc.wantHint {
				t.Fatal("optional hints changed URL-only share behavior")
			}
		})
	}
}

func TestStartupRoleHintsIgnoresStaleSettingsWhenSharingOff(t *testing.T) {
	reads := 0
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	hints := startupRoleHints(false, func(key string) string {
		reads++
		return "true"
	}, logger)
	if hints != nil || reads != 0 || logs.Len() != 0 {
		t.Fatal("disabled bridge attempted to enable or validate stale hint settings")
	}
	var noOperators *communityshare.OperatorAllowlist
	jobs, _ := communityShareJobs(eventMessage(shareURL), shareTestGuild, map[string]bool{shareTestChannel: true}, noOperators, hints)
	if len(jobs) != 0 {
		t.Fatal("disabled bridge unexpectedly produced a publication job")
	}
}
