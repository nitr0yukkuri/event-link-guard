package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Only the exact opt-in selects this runtime. A typo cannot silently start the
// full URL moderation bot instead of the isolated test sender.
func canonicalOnlyRequested(getenv func(string) string) (bool, error) {
	switch getenv("CANONICAL_SHARE_ONLY") {
	case "true":
		return true, nil
	case "", "false":
		return false, nil
	default:
		return false, errors.New("invalid canonical share-only flag")
	}
}

type canonicalOnlyConfig struct {
	token string
	guild string
	botID string
	share shareConfig
}

func loadCanonicalOnlyConfig(getenv func(string) string) (canonicalOnlyConfig, error) {
	if enabled, err := canonicalOnlyRequested(getenv); err != nil || !enabled || getenv("CANONICAL_SHARE_ENABLED") != "true" || getenv("COMMUNITY_SHARE_ENABLED") == "true" {
		return canonicalOnlyConfig{}, errors.New("canonical share-only mode requires exclusive explicit enablement")
	}
	if getenv("ENFORCE") == "true" || getenv("SPAM_ENFORCE") == "true" {
		return canonicalOnlyConfig{}, errors.New("moderation enforcement cannot run in canonical share-only mode")
	}
	token, guild, bot := getenv("CANONICAL_SHARE_DISCORD_TOKEN"), getenv("CANONICAL_SHARE_GUILD_ID"), getenv("CANONICAL_SHARE_BOT_ID")
	if token == "" || !operatorSnowflake.MatchString(guild) || !operatorSnowflake.MatchString(bot) {
		return canonicalOnlyConfig{}, errors.New("canonical share-only bot identity config invalid")
	}
	// In this mode only the explicit canonical channel allowlist is relevant;
	// generic moderation channels, Google credentials and log destinations are
	// deliberately not read. loadShareConfig validates the same exact IDs and ACK.
	channels := make(map[string]bool)
	for _, raw := range strings.Split(getenv("CANONICAL_SHARE_CHANNEL_IDS"), ",") {
		channels[strings.TrimSpace(raw)] = true
	}
	share, err := loadShareConfig(getenv, guild, "", channels)
	if err != nil || share.client == nil || len(share.operators) == 0 || share.operators[bot] {
		return canonicalOnlyConfig{}, errors.New("canonical share-only allowlist or ingress config invalid")
	}
	return canonicalOnlyConfig{token: token, guild: guild, botID: bot, share: share}, nil
}

func canonicalReadyMatches(cfg canonicalOnlyConfig, e *discordgo.Ready) bool {
	return e != nil && e.User != nil && e.User.ID == cfg.botID
}

// A genuine Discord mention is explicit operator intent. Merely typing a URL,
// mentioning another bot, or typing a lookalike mention cannot authorize a share.
// The existing exact human/guild/channel/URL policy remains authoritative.
func canonicalOnlyJob(cfg canonicalOnlyConfig, identityReady bool, m *discordgo.Message) (shareJob, bool) {
	if !identityReady || m == nil || m.GuildID != cfg.guild || !cfg.share.channels[m.ChannelID] || m.Author == nil || !cfg.share.operators[m.Author.ID] {
		return shareJob{}, false
	}
	// Require the literal mention as well as Discord's parsed mention list; a
	// reply notification or a lookalike text alone is not an explicit command.
	if !strings.Contains(m.Content, "<@"+cfg.botID+">") && !strings.Contains(m.Content, "<@!"+cfg.botID+">") {
		return shareJob{}, false
	}
	mentioned := false
	for _, user := range m.Mentions {
		if user != nil && user.ID == cfg.botID {
			mentioned = true
			break
		}
	}
	if !mentioned {
		return shareJob{}, false
	}
	raw := operatorShareURL(m, cfg.guild, cfg.share.channels, cfg.share.operators)
	if raw == "" {
		return shareJob{}, false
	}
	return shareJob{channel: m.ChannelID, url: raw}, true
}

// Discordgo Open holds its session mutex while waiting for Hello/Ready. Do
// not call Close against a blocked Open: a timeout returns to main, which
// exits nonzero and terminates the isolated process/socket. Result is buffered
// so a late operation completion never blocks the watchdog.
func waitCanonicalOperation(ctx context.Context, limit time.Duration, operation func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- operation() }()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return context.DeadlineExceeded
	case err := <-done:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
}

func runCanonicalOnly(getenv func(string) string) error {
	cfg, err := loadCanonicalOnlyConfig(getenv)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	s, err := discordgo.New("Bot " + cfg.token)
	if err != nil {
		return errors.New("canonical share-only Discord setup failed")
	}
	// Discord makes content available on messages explicitly mentioning the app.
	// No privileged MESSAGE_CONTENT, member, presence or DM intent, no guild,
	// member or message state cache. Only the library's bare Ready identity remains.
	s.Identify.Intents = discordgo.IntentsGuildMessages
	s.StateEnabled = false
	// Ordered nonblocking handlers ensure Ready is checked before message dispatch.
	// Suppress library payload diagnostics; only generic local errors are logged.
	s.SyncEvents = true
	s.LogLevel = -1
	s.ShouldReconnectOnError = false
	var ready, startupOK, wrongBot, disconnected atomic.Bool
	jobs := make(chan shareJob, 128)
	s.AddHandler(func(_ *discordgo.Session, e *discordgo.Ready) {
		if !canonicalReadyMatches(cfg, e) {
			ready.Store(false)
			wrongBot.Store(true)
			cancel()
			return
		}
		ready.Store(true)
	})
	s.AddHandler(func(_ *discordgo.Session, _ *discordgo.Disconnect) {
		ready.Store(false)
		if ctx.Err() == nil {
			disconnected.Store(true)
			cancel()
		}
	})
	s.AddHandler(func(_ *discordgo.Session, e *discordgo.MessageCreate) {
		if e == nil {
			return
		}
		j, ok := canonicalOnlyJob(cfg, startupOK.Load() && ready.Load() && !wrongBot.Load(), e.Message)
		if !ok {
			return
		}
		select {
		case <-ctx.Done():
		case jobs <- j:
		default:
			slog.Warn("canonical share-only queue full")
		}
	})
	// No queue consumer or accepted message before both Open and Ready have
	// completed. If Open blocks, fail closed without trying to acquire its mutex.
	if err := waitCanonicalOperation(ctx, 30*time.Second, s.Open); err != nil {
		cancel()
		if wrongBot.Load() {
			return errors.New("canonical share-only bot identity mismatch")
		}
		return errors.New("canonical share-only Discord startup failed or timed out")
	}
	if !ready.Load() || wrongBot.Load() || ctx.Err() != nil {
		return errors.New("canonical share-only Discord startup identity unverified")
	}
	startupOK.Store(true)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-jobs:
				if ctx.Err() != nil || wrongBot.Load() || disconnected.Load() {
					return
				}
				c, done := context.WithTimeout(ctx, 6*time.Second)
				err := cfg.share.client.Share(c, j.channel, j.url)
				done()
				if err != nil {
					slog.Warn("canonical share-only submission failed")
				}
			}
		}
	}()
	slog.Info("canonical share-only connected")
	<-ctx.Done()
	startupOK.Store(false)
	closeErr := waitCanonicalOperation(context.Background(), 5*time.Second, s.Close)
	wg.Wait()
	if closeErr != nil {
		return errors.New("canonical share-only Discord shutdown failed or timed out")
	}
	if wrongBot.Load() {
		return errors.New("canonical share-only bot identity mismatch")
	}
	if disconnected.Load() {
		return errors.New("canonical share-only Discord disconnected; explicit restart required")
	}
	return nil
}
