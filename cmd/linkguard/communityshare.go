package main

import (
	"log/slog"
	"net/url"
	"strings"

	"event-link-guard/internal/communityshare"
	"event-link-guard/internal/guard"
	"github.com/bwmarrin/discordgo"
)

// The outbound share job carries only the URL, channel allowlist key and
// coarse facets. The separate private queue envelope is used solely to
// re-check the original operator submission; no message, author or role ID
// is passed to the ingress.
type shareJob struct {
	channel string
	url     string
	hints   []string
}

// startupRoleHints is the optional hint gate at the application startup boundary.
// A stopped bridge ignores stale hint configuration; a malformed enabled hint
// mapping falls back to the existing URL-only bridge without stopping moderation.
func startupRoleHints(shareActive bool, getenv func(string) string, logger *slog.Logger) *communityshare.RoleHintMapping {
	if !shareActive {
		return nil
	}
	hints, err := communityshare.ConfigureRoleHints(
		getenv("COMMUNITY_SHARE_ROLE_HINTS_ENABLED") == "true",
		getenv("ACK_COMMUNITY_ROLE_HINTS") == "true",
		true,
		getenv("COMMUNITY_SHARE_ROLE_HINTS"),
	)
	if err != nil {
		// Generic log only: no raw mapping, error details, IDs, or URLs.
		logger.Warn("community role hints disabled: invalid configuration")
		return nil
	}
	return hints
}

func communityShareJobs(e *discordgo.MessageCreate, guild string, shareChannels map[string]bool, operators *communityshare.OperatorAllowlist, roleHints *communityshare.RoleHintMapping) ([]shareJob, bool) {
	if e == nil ||
		e.Message == nil ||
		e.GuildID != guild ||
		!shareChannels[e.ChannelID] ||
		e.Author == nil ||
		!operators.Allows(e.Author.ID) ||
		e.Author.Bot ||
		e.Author.System ||
		e.WebhookID != "" ||
		e.Type != discordgo.MessageTypeDefault {
		return nil, false
	}
	urls := guard.Extract(e.Content)
	if len(urls) == 0 {
		return nil, false
	}
	if len(urls) > 5 {
		return nil, true
	}

	// Count all extracted explicit links, before removing unsupported/private/
	// insecure links. Even one accepted link plus another rejected link makes
	// allocation of the mention to a particular event ambiguous.
	hints := roleHints.Hints(e.MentionRoles, len(urls))
	pending := make([]shareJob, 0, len(urls))
	for _, raw := range urls {
		if _, ok := guard.PublicURL(raw); !ok {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Scheme, "https") {
			continue
		}
		pending = append(pending, shareJob{channel: e.ChannelID, url: raw, hints: hints})
	}
	return pending, false
}
