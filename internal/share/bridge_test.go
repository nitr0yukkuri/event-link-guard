package share

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const guild = "123456789012345678"
const channel = "123456789012345679"

func TestBridge(t *testing.T) {
	token := strings.Repeat("x", 43)
	b, err := New("https://share.example.net/share", token, guild, channel, map[string]bool{channel: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Candidates(guild, "123456789012345680", "https://events.example.net/event")) != 0 {
		t.Fatal("unexpected channel")
	}
	p := b.Candidates(guild, channel, "private message https://events.example.net/event https://events.example.net/event https://events.example.net/private/x https://events.example.net/e?token=secret")
	if len(p) != 1 {
		t.Fatalf("candidate count: %d", len(p))
	}
	b.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://share.example.net/share" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("unexpected destination")
		}
		var fields map[string]string
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 3 || fields["url"] != p[0].URL || fields["guild_id"] != guild || fields["channel_id"] != channel {
			t.Fatal("unexpected payload")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})
	if err := b.Send(context.Background(), p[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := New("https://share.example.net/share", token, guild, channel, map[string]bool{}); err == nil {
		t.Fatal("unmonitored channel accepted")
	}
}

func TestRetryClassification(t *testing.T) {
	token := strings.Repeat("x", 43)
	for _, tc := range []struct {
		status     int
		retryAfter string
		retry      bool
	}{
		{200, "", false}, {401, "", false}, {403, "", false}, {429, "", false},
		{429, "1", true}, {429, "60", true}, {429, "61", false}, {429, "invalid", false},
		{503, "", true}, {503, "2", true}, {503, "60", false}, {400, "", false},
	} {
		b, err := New("https://share.example.net/share", token, guild, channel, map[string]bool{channel: true})
		if err != nil {
			t.Fatal(err)
		}
		b.client.Transport = transport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Retry-After": []string{tc.retryAfter}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})
		err = b.Send(context.Background(), Payload{GuildID: guild, ChannelID: channel, URL: "https://events.example.net/a"})
		var retry *RetryableError
		if errors.As(err, &retry) != tc.retry {
			t.Fatalf("status=%d retry-after=%q err=%v", tc.status, tc.retryAfter, err)
		}
		if tc.status == 429 && tc.retryAfter == "60" && (retry == nil || retry.Delay != 60*time.Second) {
			t.Fatalf("60-second advice was not preserved: %v", err)
		}
	}
}

func TestNetworkFailureAndCancellation(t *testing.T) {
	b, err := New("https://share.example.net/share", strings.Repeat("x", 43), guild, channel, map[string]bool{channel: true})
	if err != nil {
		t.Fatal(err)
	}
	b.client.Transport = transport(func(*http.Request) (*http.Response, error) { return nil, errors.New("network") })
	p := Payload{GuildID: guild, ChannelID: channel, URL: "https://events.example.net/a"}
	var retry *RetryableError
	if err := b.Send(context.Background(), p); !errors.As(err, &retry) {
		t.Fatalf("network error not retryable: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.Send(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}
