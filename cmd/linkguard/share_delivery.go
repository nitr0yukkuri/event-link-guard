package main

import (
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"event-link-guard/internal/communityshare"
	"github.com/bwmarrin/discordgo"
)

// The source ID is retained in this private local envelope solely for a
// bounded current-message check. It is never copied into shareJob, sent to
// the ingress, logged, or persisted. Expired jobs must never be sent.
type queuedShare struct {
	job       shareJob
	messageID string
	expiresAt time.Time
}

func stillShareable(m *discordgo.Message, expected shareJob, guild string, channels map[string]bool, operators *communityshare.OperatorAllowlist, hints *communityshare.RoleHintMapping) bool {
	if m == nil || m.ChannelID != expected.channel || (m.GuildID != "" && m.GuildID != guild) {
		return false
	}
	// REST messages may omit guild_id. Trust the exact previously verified
	// channel in this case, never a different channel or explicit guild.
	copyMessage := *m
	copyMessage.GuildID = guild
	jobs, tooMany := communityShareJobs(&discordgo.MessageCreate{Message: &copyMessage}, guild, channels, operators, hints)
	if tooMany {
		return false
	}
	for _, current := range jobs {
		if current.url == expected.url && slices.Equal(current.hints, expected.hints) {
			return true
		}
	}
	return false
}

type deliveryMetrics struct {
	queued, overflow, oversize, expired atomic.Uint64
	accepted, rejected, retries, abandoned, unavailable atomic.Uint64
}

func (m *deliveryMetrics) record(r communityshare.DeliveryResult) {
	if r.Attempts > 1 {
		m.retries.Add(uint64(r.Attempts - 1))
	}
	switch r.Outcome {
	case "accepted":
		m.accepted.Add(1)
	case "rejected":
		m.rejected.Add(1)
	case "source_changed_or_unavailable":
		m.unavailable.Add(1)
	default:
		m.abandoned.Add(1)
	}
}

func (m *deliveryMetrics) log(depth int) {
	slog.Info("community_share_delivery",
		"queued_total", m.queued.Load(),
		"overflow_urls_total", m.overflow.Load(),
		"over_limit_messages_total", m.oversize.Load(),
		"expired_total", m.expired.Load(),
		"accepted_total", m.accepted.Load(),
		"rejected_total", m.rejected.Load(),
		"retry_attempts_total", m.retries.Load(),
		"abandoned_total", m.abandoned.Load(),
		"source_changed_or_unavailable_total", m.unavailable.Load(),
		"queue_depth", depth)
}
