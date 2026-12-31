package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"event-link-guard/internal/communityshare"
	"event-link-guard/internal/guard"
	"event-link-guard/internal/spam"
	"github.com/bwmarrin/discordgo"
)

type job struct{ channel, id string }
type spamJob struct {
	channel, id, user string
	result            spam.Result
}

func main() {
	token, key, guild, logChannel := os.Getenv("DISCORD_TOKEN"), os.Getenv("GOOGLE_API_KEY"), os.Getenv("DISCORD_GUILD_ID"), os.Getenv("DISCORD_LOG_CHANNEL_ID")
	channels := map[string]bool{}
	for _, v := range strings.Split(os.Getenv("DISCORD_CHANNEL_IDS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			channels[v] = true
		}
	}
	if token == "" || key == "" || guild == "" || logChannel == "" || len(channels) == 0 || channels[logChannel] {
		slog.Error("required config missing or log channel is monitored")
		os.Exit(1)
	}
	if os.Getenv("ACK_URL_SHARING") != "true" {
		slog.Error("review privacy notice before enabling URL sharing")
		os.Exit(1)
	}
	enforce := os.Getenv("ENFORCE") == "true"
	spamEnforce := os.Getenv("SPAM_ENFORCE") == "true"
	spamChannels := channels
	if raw := strings.TrimSpace(os.Getenv("SPAM_CHANNEL_IDS")); raw != "" {
		spamChannels = map[string]bool{}
		for _, v := range strings.Split(raw, ",") {
			if v = strings.TrimSpace(v); v != "" {
				spamChannels[v] = true
			}
		}
	}
	if len(spamChannels) == 0 || spamChannels[logChannel] {
		slog.Error("invalid spam channel config")
		os.Exit(1)
	}
	shareChannels := map[string]bool{}
	for _, v := range strings.Split(os.Getenv("COMMUNITY_SHARE_CHANNEL_IDS"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			shareChannels[v] = true
		}
	}
	shareEnabled := os.Getenv("COMMUNITY_SHARE_ENABLED") == "true"
	operators, operatorErr := communityshare.ConfigureOperators(
		shareEnabled, os.Getenv("COMMUNITY_SHARE_OPERATOR_IDS"),
	)
	if operatorErr != nil {
		// Fail closed without interrupting unrelated URL/spam moderation.
		// Do not print the configured IDs or any incoming author ID.
		slog.Error("community share disabled: invalid operator allowlist")
		shareEnabled = false
	}
	var shareClient *communityshare.Client
	if shareEnabled {
		if os.Getenv("ACK_COMMUNITY_SHARING") != "true" {
			slog.Error("review the community sharing notice before enabling the bridge")
			os.Exit(1)
		}
		channelIDs := make([]string, 0, len(shareChannels))
		for channel := range shareChannels {
			if !channels[channel] || channel == logChannel {
				slog.Error("community share channels must be monitored channels, not the log channel")
				os.Exit(1)
			}
			channelIDs = append(channelIDs, channel)
		}
		var err error
		shareClient, err = communityshare.New(
			os.Getenv("COMMUNITY_SHARE_URL"),
			os.Getenv("COMMUNITY_SHARE_TOKEN"),
			guild,
			channelIDs,
		)
		if err != nil {
			slog.Error("community share config invalid", "error", err)
			os.Exit(1)
		}
	}
	roleHints, err := communityshare.ConfigureRoleHints(
		operatorErr == nil && os.Getenv("COMMUNITY_SHARE_ROLE_HINTS_ENABLED") == "true",
		os.Getenv("ACK_COMMUNITY_ROLE_HINTS") == "true",
		shareClient != nil,
		os.Getenv("COMMUNITY_SHARE_ROLE_HINTS"),
	)
	if err != nil {
		slog.Error("community role hints config invalid", "error", err)
		os.Exit(1)
	}
	detector := spam.New()
	spamJobs := make(chan spamJob, 128)
	shareJobs := make(chan queuedShare, 128)
	var shareStats deliveryMetrics
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		slog.Error("discord setup failed")
		os.Exit(1)
	}
	s.Identify.Intents = discordgo.IntentsGuildMessages | discordgo.IntentsMessageContent
	checker := guard.NewGoogle(key)
	jobs := make(chan job, 64)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var wg sync.WaitGroup
	enqueue := func(g, c, id string) {
		if g != guild || !channels[c] || id == "" {
			return
		}
		select {
		case <-ctx.Done():
		case jobs <- job{c, id}:
		default:
			slog.Warn("queue full; message not inspected", "channel", c, "message", id)
		}
	}
	enqueueCommunityShare := func(e *discordgo.MessageCreate) {
		if shareClient == nil {
			return
		}
		pending, tooMany := communityShareJobs(e, guild, shareChannels, operators, roleHints)
		if tooMany {
			shareStats.oversize.Add(1)
			slog.Warn("community share message exceeded URL limit")
			return
		}
		for idx, pendingJob := range pending {
			if e.ID == "" {
				return
			}
			queued := queuedShare{job: pendingJob, messageID: e.ID, expiresAt: time.Now().Add(2 * time.Minute)}
			select {
			case <-ctx.Done():
				return
			case shareJobs <- queued:
				shareStats.queued.Add(1)
			default:
				shareStats.overflow.Add(uint64(len(pending) - idx))
				slog.Warn("community share queue full")
				return
			}
		}
	}
	s.AddHandler(func(_ *discordgo.Session, e *discordgo.MessageCreate) {
		if e.Message != nil {
			if e.GuildID == guild && spamChannels[e.ChannelID] && e.Author != nil && !e.Author.Bot && e.WebhookID == "" {
				r := detector.Observe(e.Author.ID, e.ID, e.Content)
				if r.CapacityExceeded {
					slog.Warn("spam detector capacity exceeded")
				}
				if r.Reason != "" {
					slog.Info("spam detection", "message", e.ID, "user", e.Author.ID, "reason", r.Reason, "count", r.Count)
					if r.Alert || spamEnforce {
						select {
						case <-ctx.Done():
						case spamJobs <- spamJob{e.ChannelID, e.ID, e.Author.ID, r}:
						default:
							slog.Warn("spam action queue full", "message", e.ID)
						}
					}
				}
			}
			enqueueCommunityShare(e)
			enqueue(e.GuildID, e.ChannelID, e.ID)
		}
	})
	s.AddHandler(func(_ *discordgo.Session, e *discordgo.MessageUpdate) {
		if e.Message != nil {
			enqueue(e.GuildID, e.ChannelID, e.ID)
		}
	})
	// Spam actions run independently of slow external URL lookups.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-spamJobs:
				action := "retained"
				if spamEnforce && ctx.Err() == nil {
					if err := s.ChannelMessageDelete(j.channel, j.id); err != nil {
						action = "delete_failed"
					} else {
						action = "deleted"
					}
				}
				slog.Info("spam action", "message", j.id, "reason", j.result.Reason, "action", action)
				if j.result.Alert && ctx.Err() == nil {
					msg := fmt.Sprintf("連投検知: %s / %s\nuser: `%s` channel: `%s` message: `%s`\ncount: %d（同一ユーザーの通知は30秒間抑制）", j.result.Reason, action, j.user, j.channel, j.id, j.result.Count)
					if _, err := s.ChannelMessageSendComplex(logChannel, &discordgo.MessageSend{Content: msg, AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}}); err != nil {
						slog.Warn("spam audit notification failed", "message", j.id)
					}
				}
			}
		}
	}()
	if shareClient != nil {
		wg.Add(2)
		go func() {
			defer wg.Done()
			var cooldown time.Time
			for {
				select {
				case <-ctx.Done():
					return
				case queued := <-shareJobs:
					if !time.Now().Before(queued.expiresAt) {
						shareStats.expired.Add(1)
						continue
					}
					c, expire := context.WithDeadline(ctx, queued.expiresAt)
					c, done := context.WithTimeout(c, 80*time.Second)
					j := queued.job
					result := communityshare.Deliver(c, cooldown, func(attempt context.Context) error {
						return shareClient.ShareWithHints(attempt, j.channel, j.url, j.hints)
					}, func(check context.Context) bool {
						check, cancelCheck := context.WithTimeout(check, 5*time.Second)
						defer cancelCheck()
						m, err := s.ChannelMessage(j.channel, queued.messageID, discordgo.WithContext(check))
						if err != nil || m == nil || m.ID != queued.messageID {
							return false
						}
						return stillShareable(m, j, guild, shareChannels, operators, roleHints)
					})
					done()
					expire()
					if result.CooldownUntil.After(cooldown) {
						cooldown = result.CooldownUntil
					}
					shareStats.record(result)
				}
			}
		}()
		go func() {
			defer wg.Done()
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					shareStats.log(len(shareJobs))
				}
			}
		}()
	}
	// One URL worker keeps external API load bounded.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-jobs:
				m, err := s.ChannelMessage(j.channel, j.id)
				if err != nil {
					slog.Warn("message fetch failed", "message", j.id)
					continue
				}
				if m.Author == nil || m.Author.Bot || m.WebhookID != "" {
					continue
				}
				if len(guard.Extract(m.Content)) == 0 {
					continue
				}
				c, done := context.WithTimeout(ctx, 12*time.Second)
				r := guard.Inspect(c, checker, m.Content)
				done()
				if r.Verdict == guard.NoMatch {
					continue
				}
				action := "retained"
				if r.Verdict == guard.Threat && enforce {
					current, err := s.ChannelMessage(j.channel, j.id)
					if err == nil && current.Content == m.Content && ctx.Err() == nil {
						if err = s.ChannelMessageDelete(j.channel, j.id); err == nil {
							action = "deleted"
						} else {
							action = "delete_failed"
						}
					} else {
						action = "changed_or_unavailable"
					}
				}
				slog.Info("inspection", "message", j.id, "channel", j.channel, "verdict", r.Verdict, "action", action, "reason", r.Reason)
				// No user content, URL, mention or secret is re-published.
				msg := fmt.Sprintf("URL検査: %s / %s\nchannel: `%s` message: `%s`\nreason: `%s`", r.Verdict, action, j.channel, j.id, r.Reason)
				if r.Verdict == guard.Threat {
					msg += "\n危険な可能性があります。検知の正確性は保証されません。 Advisory provided by Google: <https://developers.google.com/safe-browsing/v4/advisory>"
				}
				if _, err = s.ChannelMessageSendComplex(logChannel, &discordgo.MessageSend{Content: msg, AllowedMentions: &discordgo.MessageAllowedMentions{Parse: []discordgo.AllowedMentionType{}}}); err != nil {
					slog.Warn("audit notification failed", "message", j.id)
				}
			}
		}
	}()
	if err = s.Open(); err != nil {
		slog.Error("discord gateway connection failed")
		cancel()
		wg.Wait()
		os.Exit(1)
	}
	slog.Info("started", "enforce", enforce, "spam_enforce", spamEnforce, "community_share", shareClient != nil, "community_role_hints", roleHints != nil)
	<-ctx.Done()
	_ = s.Close()
	wg.Wait()
	if shareClient != nil {
		shareStats.log(len(shareJobs))
	}
}
