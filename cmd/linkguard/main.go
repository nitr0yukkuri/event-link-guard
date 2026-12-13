package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"event-link-guard/internal/guard"
	"event-link-guard/internal/share"
	"event-link-guard/internal/spam"
	"fmt"
	"github.com/bwmarrin/discordgo"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type job struct{ channel, id string }
type spamJob struct {
	channel, id, user string
	result            spam.Result
}

// shareJob stores only the URL to forward and the minimum transient evidence
// needed to check the source message. It does not retain the message body.
type shareJob struct {
	payload             share.Payload
	messageID, authorID string
	contentHash         [32]byte
	retried             bool
}

func unchangedShareMessage(job shareJob, current *discordgo.Message) bool {
	return current != nil && current.Author != nil && job.messageID != "" && job.authorID != "" &&
		current.ID == job.messageID && current.ChannelID == job.payload.ChannelID &&
		current.Author.ID == job.authorID && !current.Author.Bot && current.WebhookID == "" &&
		sha256.Sum256([]byte(current.Content)) == job.contentHash
}

// checkAndSend is deliberately bounded and never sends after a failed check.
func checkAndSend(ctx context.Context, job shareJob, fetch func(context.Context, string, string) (*discordgo.Message, error), send func(context.Context, share.Payload) error) error {
	verifyCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	current, err := fetch(verifyCtx, job.payload.ChannelID, job.messageID)
	verifyErr := verifyCtx.Err()
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if verifyErr != nil || err != nil {
		if verifyErr == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
			return &share.RetryableError{Delay: time.Second}
		}
		var rate *discordgo.RateLimitError
		if errors.As(err, &rate) && rate != nil && rate.RateLimit != nil && rate.TooManyRequests != nil {
			delay := rate.RetryAfter
			if delay >= 0 && delay <= 2*time.Second {
				if delay < time.Second {
					delay = time.Second
				}
				return &share.RetryableError{Delay: delay}
			}
			return errors.New("share message unavailable")
		}
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest != nil && rest.Response != nil {
			if rest.Response.StatusCode >= 500 && rest.Response.StatusCode <= 599 {
				if delay, ok := share.RetryDelay(rest.Response.StatusCode, rest.Response.Header.Get("Retry-After"), time.Now()); ok {
					return &share.RetryableError{Delay: delay}
				}
			}
			return errors.New("share message unavailable")
		}
		var network net.Error
		if errors.As(err, &network) && !errors.Is(err, context.Canceled) {
			return &share.RetryableError{Delay: time.Second}
		}
		return errors.New("share message unavailable")
	}
	if !unchangedShareMessage(job, current) {
		return errors.New("share message changed or unavailable")
	}
	return send(ctx, job.payload)
}

// Disable DiscordGo's automatic 429 sleep for this verification. Its default
// sleep ignores cancellation; the caller applies its own bounded retry policy.
// The SDK's rate-limit bucket lock can still wait independently of context.
func fetchShareMessage(ctx context.Context, session *discordgo.Session, channel, id string) (*discordgo.Message, error) {
	return session.ChannelMessage(channel, id, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false))
}

var errShareRetryScheduled = errors.New("share retry scheduled")
var errShareRetryQueueFull = errors.New("share retry queue full")

// Retry at most once, checking the original Discord message on every attempt.
// The in-memory queue remains best-effort; restarts and a full queue lose work.
func checkAndSendWithRetry(ctx context.Context, job shareJob, fetch func(context.Context, string, string) (*discordgo.Message, error), send func(context.Context, share.Payload) error, wait func(context.Context, time.Duration) error) error {
	err := checkAndSend(ctx, job, fetch, send)
	var transient *share.RetryableError
	if !errors.As(err, &transient) || ctx.Err() != nil {
		return err
	}
	if err := wait(ctx, transient.Delay); err != nil {
		return err
	}
	return checkAndSend(ctx, job, fetch, send)
}

// deliverShareJob retries each share at most once. Longer waits are handed to
// the bounded scheduler so the sender can continue processing new messages.
func deliverShareJob(ctx context.Context, job shareJob, fetch func(context.Context, string, string) (*discordgo.Message, error), send func(context.Context, share.Payload) error, wait func(context.Context, time.Duration) error, retries *shareRetryQueue) error {
	if job.retried {
		return checkAndSend(ctx, job, fetch, send)
	}
	return checkAndSendWithRetry(ctx, job, fetch, send, func(c context.Context, delay time.Duration) error {
		if delay <= 2*time.Second {
			return wait(c, delay)
		}
		if retries.schedule(c, job, delay) {
			return errShareRetryScheduled
		}
		return errShareRetryQueueFull
	})
}

func waitForShareRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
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
	var bridge *share.Bridge
	shareJobs := make(chan shareJob, 64)
	if os.Getenv("COMMUNITY_SHARE_ENABLED") == "true" {
		if os.Getenv("ACK_COMMUNITY_WEB_SHARING") != "true" {
			slog.Error("review community web sharing notice before enabling")
			os.Exit(1)
		}
		var err error
		bridge, err = share.New(os.Getenv("COMMUNITY_SHARE_ENDPOINT"), os.Getenv("COMMUNITY_SHARE_TOKEN"), guild, os.Getenv("COMMUNITY_SHARE_CHANNEL_IDS"), channels)
		if err != nil {
			slog.Error("invalid community share configuration")
			os.Exit(1)
		}
	}
	detector := spam.New()
	spamJobs := make(chan spamJob, 128)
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
	// Community sharing is independent of moderation. Never block the URL worker.
	if bridge != nil {
		retries := newShareRetryQueue(64, 2*time.Second)
		wg.Add(1)
		go func() { defer wg.Done(); retries.run(ctx, shareJobs) }()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-shareJobs:
					fetch := func(c context.Context, channel, id string) (*discordgo.Message, error) {
						return fetchShareMessage(c, s, channel, id)
					}
					err := deliverShareJob(ctx, job, fetch, bridge.Send, waitForShareRetry, retries)
					if job.retried {
						retries.completedRetry(ctx)
					}
					if errors.Is(err, errShareRetryQueueFull) {
						slog.Warn("community share retry queue full")
					} else if err != nil && !errors.Is(err, errShareRetryScheduled) {
						slog.Warn("community share skipped or failed")
					}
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
					if bridge != nil {
						for _, p := range bridge.Candidates(guild, j.channel, m.Content) {
							item := shareJob{payload: p, messageID: j.id, authorID: m.Author.ID, contentHash: sha256.Sum256([]byte(m.Content))}
							select {
							case <-ctx.Done():
							case shareJobs <- item:
							default:
								slog.Warn("community share queue full")
							}
						}
					}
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
	slog.Info("started", "enforce", enforce, "spam_enforce", spamEnforce)
	<-ctx.Done()
	_ = s.Close()
	wg.Wait()
}
