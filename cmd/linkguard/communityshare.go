package main

import (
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
