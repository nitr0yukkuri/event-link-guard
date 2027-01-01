package main

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"event-link-guard/internal/communityshare"
	"event-link-guard/internal/guard"
	"github.com/bwmarrin/discordgo"
)

var operatorSnowflake = regexp.MustCompile(`^\d{17,22}$`)

type shareConfig struct {
	client   *communityshare.Client
	channels map[string]bool
	// nil means the existing legacy forwarding mode. Canonical mode requires
	// an explicit non-empty operator allowlist, never an inferred role.
	operators map[string]bool
}

func loadShareConfig(getenv func(string) string, guild, logChannel string, monitored map[string]bool) (shareConfig, error) {
	legacy := getenv("COMMUNITY_SHARE_ENABLED") == "true"
	canonical := getenv("CANONICAL_SHARE_ENABLED") == "true"
	if legacy && canonical {
		return shareConfig{}, errors.New("legacy and canonical community share modes must be isolated")
	}
	if !legacy && !canonical {
		return shareConfig{}, nil
	}
	prefix, ack := "COMMUNITY_SHARE_", "ACK_COMMUNITY_SHARING"
	var operators map[string]bool
	if canonical {
		prefix, ack = "CANONICAL_SHARE_", "ACK_OPERATOR_ONLY_SHARING"
		// Never silently fall back to or reuse configured legacy credentials.
		canonicalURL, err := url.Parse(getenv(prefix + "URL"))
		if err != nil || canonicalURL.Scheme != "https" || canonicalURL.Hostname() == "" || canonicalURL.User != nil || canonicalURL.Path != "/share" || canonicalURL.RawPath != "" || canonicalURL.RawQuery != "" || canonicalURL.ForceQuery || strings.Contains(getenv(prefix+"URL"), "#") {
			return shareConfig{}, errors.New("invalid canonical community share endpoint")
		}
		if legacyURL := getenv("COMMUNITY_SHARE_URL"); legacyURL != "" {
			legacyEndpoint, err := url.Parse(legacyURL)
			if err != nil || legacyEndpoint.Hostname() == "" || normalizedHost(legacyEndpoint) == normalizedHost(canonicalURL) {
				return shareConfig{}, errors.New("canonical community share host must be separate")
			}
		}
		if legacyToken := getenv("COMMUNITY_SHARE_TOKEN"); legacyToken != "" && getenv(prefix+"TOKEN") == legacyToken {
			return shareConfig{}, errors.New("canonical community share credential must be separate")
		}
		operators = make(map[string]bool)
		for _, raw := range strings.Split(getenv(prefix+"OPERATOR_IDS"), ",") {
			id := strings.TrimSpace(raw)
			if !operatorSnowflake.MatchString(id) {
				return shareConfig{}, errors.New("canonical community share operator allowlist invalid")
			}
			operators[id] = true
		}
	}
	if getenv(ack) != "true" {
		return shareConfig{}, errors.New("review the applicable community sharing notice before enabling the bridge")
	}
	channels := map[string]bool{}
	for _, v := range strings.Split(getenv(prefix+"CHANNEL_IDS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			channels[v] = true
		} else if canonical {
			return shareConfig{}, errors.New("canonical community share channel allowlist invalid")
		}
	}
	channelIDs := make([]string, 0, len(channels))
	for channel := range channels {
		if !monitored[channel] || channel == logChannel {
			return shareConfig{}, errors.New("community share channels must be monitored channels, not the log channel")
		}
		channelIDs = append(channelIDs, channel)
	}
	client, err := communityshare.New(getenv(prefix+"URL"), getenv(prefix+"TOKEN"), guild, channelIDs)
	if err != nil {
		return shareConfig{}, err
	}
	return shareConfig{client: client, channels: channels, operators: operators}, nil
}

// Compare host identity regardless of case, terminal DNS dot, explicit port or
// encoded path. Distinct DNS aliases must still be verified by the operator.
func normalizedHost(u *url.URL) string {
	return strings.ToLower(strings.TrimRight(u.Hostname(), "."))
}

// operatorShareURL is used only for the new canonical path. Actor ID is checked
// in memory and never forwarded or added to the queue. A message with several
// distinct URLs is ambiguous: reject the whole message, not a selected subset.
func operatorShareURL(m *discordgo.Message, guild string, channels, operators map[string]bool) string {
	if m == nil || m.GuildID != guild || !channels[m.ChannelID] || m.Author == nil || !operators[m.Author.ID] || m.Author.Bot || m.Author.System || m.WebhookID != "" || m.Type != discordgo.MessageTypeDefault {
		return ""
	}
	urls := guard.Extract(m.Content)
	if len(urls) != 1 {
		return ""
	}
	raw, ok := guard.PublicURL(urls[0])
	if !ok {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return ""
	}
	// The legacy extractor may absorb adjacent Markdown links into a single
	// token. Never forward an ambiguous nested URL in canonical mode, even
	// when the inner scheme is percent-encoded in the path.
	lower := strings.ToLower(raw)
	path := strings.ToLower(u.Path)
	if strings.Count(lower, "https://")+strings.Count(lower, "http://") != 1 || strings.Contains(path, "https://") || strings.Contains(path, "http://") {
		return ""
	}
	return raw
}
