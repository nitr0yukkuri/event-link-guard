package communityshare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	testGuild   = "12345678901234567"
	testChannel = "23456789012345678"
	testToken   = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
)

func TestShareSendsOnlyAllowedURLFields(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/share" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Fatal("missing bearer authorization")
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Fatalf("unexpected content type %q", got)
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if len(payload) != 3 || payload["guild_id"] != testGuild || payload["channel_id"] != testChannel || payload["url"] != "https://events.example.org/hackathon/1" {
			t.Fatalf("unexpected payload: %#v", payload)
		}
		for _, forbidden := range []string{"content", "author", "author_id", "message_id", "message", "attachments"} {
			if _, exists := payload[forbidden]; exists {
				t.Fatalf("payload contains %q", forbidden)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"accepted":true,"duplicate":false}`))
	}))
	defer server.Close()

	client, err := New(server.URL+"/share", testToken, testGuild, []string{testChannel})
	if err != nil {
		t.Fatal(err)
	}
	testHTTP := server.Client()
	testHTTP.Timeout = client.http.Timeout
	testHTTP.CheckRedirect = client.http.CheckRedirect
	client.http = testHTTP

	if err := client.Share(context.Background(), testChannel, "https://events.example.org/hackathon/1"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("got %d requests, want 1", calls.Load())
	}
}

func TestShareRejectsUnconfiguredChannelAndSensitiveURL(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer server.Close()

	client, err := New(server.URL+"/share", testToken, testGuild, []string{testChannel})
	if err != nil {
		t.Fatal(err)
	}
	testHTTP := server.Client()
	testHTTP.CheckRedirect = client.http.CheckRedirect
	client.http = testHTTP

	for _, tc := range []struct{ channel, rawURL string }{
		{"34567890123456789", "https://events.example.org/hackathon/1"},
		{testChannel, "https://events.example.org/hackathon/1?token=private"},
		{testChannel, "http://events.example.org/hackathon/1"},
	} {
		if err := client.Share(context.Background(), tc.channel, tc.rawURL); err == nil {
			t.Fatalf("Share(%q, %q) unexpectedly succeeded", tc.channel, tc.rawURL)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid shares made %d requests", calls.Load())
	}
}

func TestNewRequiresHTTPSAndExplicitAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, secret, guild string
		channels                      []string
	}{
		{"http endpoint", "http://example.org/share", testToken, testGuild, []string{testChannel}},
		{"path", "https://example.org/other", testToken, testGuild, []string{testChannel}},
		{"query", "https://example.org/share?x=1", testToken, testGuild, []string{testChannel}},
		{"bad token", "https://example.org/share", "short", testGuild, []string{testChannel}},
		{"bad guild", "https://example.org/share", testToken, "guild", []string{testChannel}},
		{"no channels", "https://example.org/share", testToken, testGuild, nil},
		{"bad channel", "https://example.org/share", testToken, testGuild, []string{"not-a-snowflake"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(tc.endpoint, tc.secret, tc.guild, tc.channels); err == nil {
				t.Fatal("New unexpectedly succeeded")
			}
		})
	}
}

func TestShareErrorDoesNotEchoURLOrSecret(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("internal error"))
	}))
	defer server.Close()

	client, err := New(server.URL+"/share", testToken, testGuild, []string{testChannel})
	if err != nil {
		t.Fatal(err)
	}
	testHTTP := server.Client()
	testHTTP.CheckRedirect = client.http.CheckRedirect
	client.http = testHTTP

	secretURL := "https://events.example.org/hackathon/1"
	err = client.Share(context.Background(), testChannel, secretURL)
	if err == nil {
		t.Fatal("Share unexpectedly succeeded")
	}
	if strings.Contains(err.Error(), secretURL) || strings.Contains(err.Error(), testToken) {
		t.Fatal("error leaked request data")
	}
}

func TestShareDoesNotFollowRedirects(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalls.Add(1)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer target.Close()

	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", target.URL+"/share")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer endpoint.Close()

	client, err := New(endpoint.URL+"/share", testToken, testGuild, []string{testChannel})
	if err != nil {
		t.Fatal(err)
	}
	testHTTP := endpoint.Client()
	testHTTP.CheckRedirect = client.http.CheckRedirect
	client.http = testHTTP

	err = client.Share(context.Background(), testChannel, "https://events.example.org/hackathon/1")
	if err == nil {
		t.Fatal("Share unexpectedly succeeded after a redirect")
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target received %d requests", targetCalls.Load())
	}
}

// Receipt replay is receiver-owned. The sender doesn't persist Discord IDs or
// auto-retry a failed share. An accepted duplicate remains a successful receipt.
func TestDuplicateReceiptDoesNotRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 3 {
			t.Error("invalid replay payload")
		}
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"accepted":true,"duplicate":false}`))
		} else {
			_, _ = w.Write([]byte(`{"accepted":true,"duplicate":true}`))
		}
	}))
	defer server.Close()
	client, err := New(server.URL+"/share", testToken, testGuild, []string{testChannel})
	if err != nil {
		t.Fatal(err)
	}
	client.http = server.Client()
	for i := 0; i < 2; i++ {
		if err := client.Share(context.Background(), testChannel, "https://events.example.org/hackathon/1"); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected receipt request count: %d", calls.Load())
	}
}
