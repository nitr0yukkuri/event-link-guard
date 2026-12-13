// Package share forwards only eligible official URLs, never message text or authors.
package share

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"event-link-guard/internal/guard"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var validToken = regexp.MustCompile("^[A-Za-z0-9_-]{43,128}$")
var snowflake = regexp.MustCompile("^[0-9]{17,22}$")

type Bridge struct {
	endpoint, token, guild string
	channels               map[string]bool
	client                 *http.Client
}

type Payload struct {
	GuildID   string `json:"guild_id"`
	ChannelID string `json:"channel_id"`
	URL       string `json:"url"`
}

func New(endpoint, token, guild, rawChannels string, monitored map[string]bool) (*Bridge, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "/share" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Port() != "" || !validToken.MatchString(token) || !snowflake.MatchString(guild) {
		return nil, errors.New("invalid community share configuration")
	}
	channels := map[string]bool{}
	for _, raw := range strings.Split(rawChannels, ",") {
		c := strings.TrimSpace(raw)
		if !snowflake.MatchString(c) || !monitored[c] {
			return nil, errors.New("share channel must also be a monitored channel")
		}
		channels[c] = true
	}
	if len(channels) == 0 {
		return nil, errors.New("missing share channels")
	}
	return &Bridge{endpoint: endpoint, token: token, guild: guild, channels: channels, client: &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Candidates is called only after URL inspection returns NO_MATCH. Restrict
// to HTTPS, public URLs and a bounded number of explicit links.
func (b *Bridge) Candidates(guild, channel, content string) []Payload {
	if b == nil || guild != b.guild || !b.channels[channel] {
		return nil
	}
	raw := guard.Extract(content)
	if len(raw) > 8 {
		return nil
	}
	out := make([]Payload, 0, len(raw))
	for _, value := range raw {
		safe, ok := guard.PublicURL(value)
		if !ok || len(safe) > 1200 || !strings.HasPrefix(strings.ToLower(safe), "https://") {
			continue
		}
		out = append(out, Payload{GuildID: guild, ChannelID: channel, URL: safe})
	}
	return out
}

// RetryableError carries no URL, token or response body.
type RetryableError struct{ Delay time.Duration }

func (e *RetryableError) Error() string { return "share temporarily unavailable" }

// RetryDelay declines a retry when the server requests too long a delay.
// An absent Retry-After on 429 is not enough information to retry safely.
func RetryDelay(status int, raw string, now time.Time) (time.Duration, bool) {
	const fallback = time.Second
	maxDelay := 2 * time.Second
	if status == http.StatusTooManyRequests {
		maxDelay = 60 * time.Second
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, status != http.StatusTooManyRequests
	}
	var d time.Duration
	if n, err := strconv.Atoi(raw); err == nil {
		if n < 0 || n > int(maxDelay/time.Second) {
			return 0, false
		}
		d = time.Duration(n) * time.Second
	} else if at, err := http.ParseTime(raw); err == nil {
		d = at.Sub(now)
		if d < 0 {
			d = 0
		}
		if d > maxDelay {
			return 0, false
		}
	} else {
		return 0, false
	}
	if d < fallback {
		d = fallback
	}
	return d, true
}

// Send transmits one URL to the trusted receiver. No redirect, no raw error
// body or URL logging; callers may re-share a URL if a bounded queue drops it.
func (b *Bridge) Send(ctx context.Context, p Payload) error {
	if b == nil || p.GuildID != b.guild || !b.channels[p.ChannelID] {
		return errors.New("invalid share payload")
	}
	safe, ok := guard.PublicURL(p.URL)
	if !ok || len(safe) > 1200 || !strings.HasPrefix(strings.ToLower(safe), "https://") {
		return errors.New("invalid share URL")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return errors.New("share encode failed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("share request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &RetryableError{Delay: time.Second}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 && resp.StatusCode <= 599 {
			if delay, ok := RetryDelay(resp.StatusCode, resp.Header.Get("Retry-After"), time.Now()); ok {
				return &RetryableError{Delay: delay}
			}
		}
		return errors.New("share rejected")
	}
	return nil
}
