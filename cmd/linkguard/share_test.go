package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"event-link-guard/internal/share"
	"github.com/bwmarrin/discordgo"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestUnchangedShareMessage(t *testing.T) {
	msg := func() *discordgo.Message {
		return &discordgo.Message{ID: "message", ChannelID: "channel", Content: "https://events.example.net/a", Author: &discordgo.User{ID: "author"}}
	}
	base := msg()
	job := shareJob{payload: share.Payload{ChannelID: "channel"}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(base.Content))}
	if !unchangedShareMessage(job, msg()) {
		t.Fatal("unchanged message rejected")
	}
	cases := map[string]func(*discordgo.Message){
		"edited":         func(m *discordgo.Message) { m.Content = "https://events.example.net/b" },
		"other author":   func(m *discordgo.Message) { m.Author.ID = "other" },
		"bot":            func(m *discordgo.Message) { m.Author.Bot = true },
		"webhook":        func(m *discordgo.Message) { m.WebhookID = "webhook" },
		"channel":        func(m *discordgo.Message) { m.ChannelID = "other" },
		"message":        func(m *discordgo.Message) { m.ID = "other" },
		"missing author": func(m *discordgo.Message) { m.Author = nil },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			current := msg()
			change(current)
			if unchangedShareMessage(job, current) {
				t.Fatal("changed message accepted")
			}
		})
	}
	if unchangedShareMessage(job, nil) {
		t.Fatal("deleted message accepted")
	}
	job.authorID = ""
	if unchangedShareMessage(job, msg()) {
		t.Fatal("missing original author accepted")
	}
}

func TestCheckAndSend(t *testing.T) {
	content := "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	for _, tc := range []struct {
		name     string
		current  *discordgo.Message
		fetchErr error
		wantSend bool
	}{
		{"unchanged", &discordgo.Message{ID: "message", ChannelID: "channel", Content: content, Author: &discordgo.User{ID: "author"}}, nil, true},
		{"edited", &discordgo.Message{ID: "message", ChannelID: "channel", Content: "changed", Author: &discordgo.User{ID: "author"}}, nil, false},
		{"deleted", nil, errors.New("not found"), false},
		{"timeout", nil, context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			fetch := func(ctx context.Context, channel, id string) (*discordgo.Message, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("missing fetch deadline")
				}
				return tc.current, tc.fetchErr
			}
			send := func(ctx context.Context, p share.Payload) error { sent++; return nil }
			err := checkAndSend(context.Background(), job, fetch, send)
			if (sent == 1) != tc.wantSend || (err == nil) != tc.wantSend {
				t.Fatalf("sent=%d err=%v", sent, err)
			}
		})
	}
}

func TestRetryRechecksMessage(t *testing.T) {
	content := "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	for _, tc := range []struct {
		name                string
		changed, cancel     bool
		first               error
		wantFetch, wantSend int
	}{
		{"temporary success", false, false, &share.RetryableError{Delay: time.Second}, 2, 2},
		{"edited before retry", true, false, &share.RetryableError{Delay: time.Second}, 2, 1},
		{"cancelled while waiting", false, true, &share.RetryableError{Delay: time.Second}, 1, 1},
		{"permanent failure", false, false, errors.New("unauthorized"), 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetched, sent := 0, 0
			fetch := func(context.Context, string, string) (*discordgo.Message, error) {
				fetched++
				c := content
				if tc.changed && fetched > 1 {
					c = "edited"
				}
				return &discordgo.Message{ID: "message", ChannelID: "channel", Content: c, Author: &discordgo.User{ID: "author"}}, nil
			}
			send := func(context.Context, share.Payload) error {
				sent++
				if sent == 1 {
					return tc.first
				}
				return nil
			}
			wait := func(context.Context, time.Duration) error {
				if tc.cancel {
					return context.Canceled
				}
				return nil
			}
			err := checkAndSendWithRetry(context.Background(), job, fetch, send, wait)
			if fetched != tc.wantFetch || sent != tc.wantSend {
				t.Fatalf("fetch=%d sent=%d", fetched, sent)
			}
			if tc.name == "temporary success" && err != nil {
				t.Fatal(err)
			}
			if tc.name != "temporary success" && err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestRetryIsBounded(t *testing.T) {
	content := "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	fetch := func(context.Context, string, string) (*discordgo.Message, error) {
		return &discordgo.Message{ID: "message", ChannelID: "channel", Content: content, Author: &discordgo.User{ID: "author"}}, nil
	}
	sent := 0
	send := func(context.Context, share.Payload) error { sent++; return &share.RetryableError{Delay: time.Second} }
	wait := func(context.Context, time.Duration) error { return nil }
	if err := checkAndSendWithRetry(context.Background(), job, fetch, send, wait); err == nil || sent != 2 {
		t.Fatalf("sent=%d err=%v", sent, err)
	}
}

type shareRoundTripper func(*http.Request) (*http.Response, error)

func (f shareRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiscordVerificationDoesNotAutoSleepOn429(t *testing.T) {
	session, err := discordgo.New("Bot synthetic")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	session.Client = &http.Client{Transport: shareRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"retry_after":3600}`)), Request: r}, nil
	})}
	done := make(chan error, 1)
	go func() {
		_, fetchErr := fetchShareMessage(context.Background(), session, "123456789012345678", "223456789012345678")
		done <- fetchErr
	}()
	select {
	case err = <-done:
		var limited *discordgo.RateLimitError
		if !errors.As(err, &limited) || limited.RetryAfter != time.Hour {
			t.Fatalf("expected explicit hour-long rate limit, got %T", err)
		}
		if calls != 1 {
			t.Fatalf("SDK unexpectedly retried: calls=%d", calls)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SDK waited on the 429 response")
	}
}

func TestRetryTransientDiscordVerification(t *testing.T) {
	const content = "https://events.example.net/a"
	job := shareJob{payload: share.Payload{ChannelID: "channel", URL: content}, messageID: "message", authorID: "author", contentHash: sha256.Sum256([]byte(content))}
	rest := func(status int, retry string) error {
		h := make(http.Header)
		if retry != "" {
			h.Set("Retry-After", retry)
		}
		return &discordgo.RESTError{Response: &http.Response{StatusCode: status, Header: h}, ResponseBody: []byte("private response marker")}
	}
	limit := func(delay time.Duration) error {
		return &discordgo.RateLimitError{RateLimit: &discordgo.RateLimit{TooManyRequests: &discordgo.TooManyRequests{RetryAfter: delay}}}
	}
	for _, tc := range []struct {
		name                string
		first               error
		changed             bool
		wantFetch, wantSend int
		success             bool
	}{
		{"timeout", context.DeadlineExceeded, false, 2, 1, true},
		{"network", &net.DNSError{Err: "temporary", Name: "secret.invalid"}, false, 2, 1, true},
		{"503", rest(503, ""), false, 2, 1, true},
		{"503 retry too long", rest(503, "10"), false, 1, 0, false},
		{"rate limit 1s", limit(time.Second), false, 2, 1, true},
		{"rate limit 3s", limit(3 * time.Second), false, 1, 0, false},
		{"malformed rate limit", &discordgo.RateLimitError{}, false, 1, 0, false},
		{"unauthorized", rest(401, ""), false, 1, 0, false},
		{"forbidden", rest(403, ""), false, 1, 0, false},
		{"deleted", rest(404, ""), false, 1, 0, false},
		{"changed before retry", context.DeadlineExceeded, true, 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetched, sent := 0, 0
			fetch := func(context.Context, string, string) (*discordgo.Message, error) {
				fetched++
				if fetched == 1 {
					return nil, tc.first
				}
				text := content
				if tc.changed {
					text = "changed"
				}
				return &discordgo.Message{ID: "message", ChannelID: "channel", Content: text, Author: &discordgo.User{ID: "author"}}, nil
			}
			send := func(context.Context, share.Payload) error { sent++; return nil }
			wait := func(_ context.Context, d time.Duration) error {
				if d < time.Second || d > 2*time.Second {
					t.Errorf("invalid delay %v", d)
				}
				return nil
			}
			err := checkAndSendWithRetry(context.Background(), job, fetch, send, wait)
			if fetched != tc.wantFetch || sent != tc.wantSend || (err == nil) != tc.success {
				t.Fatalf("fetch=%d sent=%d err=%v", fetched, sent, err)
			}
			if err != nil && (strings.Contains(err.Error(), "private response marker") || strings.Contains(err.Error(), "secret.invalid")) {
				t.Fatal("error leaked private upstream data")
			}
		})
	}
}

func TestDiscordVerificationRetryStopsOnCancellationAndRepeatedFailure(t *testing.T) {
	job := shareJob{payload: share.Payload{ChannelID: "channel"}, messageID: "message", authorID: "author"}
	for _, cancel := range []bool{false, true} {
		calls := 0
		fetch := func(context.Context, string, string) (*discordgo.Message, error) {
			calls++
			return nil, context.DeadlineExceeded
		}
		send := func(context.Context, share.Payload) error { t.Fatal("sent without verifying message"); return nil }
		wait := func(context.Context, time.Duration) error {
			if cancel {
				return context.Canceled
			}
			return nil
		}
		err := checkAndSendWithRetry(context.Background(), job, fetch, send, wait)
		expected := 2
		if cancel {
			expected = 1
		}
		if err == nil || calls != expected {
			t.Fatalf("cancel=%v calls=%d err=%v", cancel, calls, err)
		}
	}
}
