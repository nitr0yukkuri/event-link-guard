package communityshare

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	roleCloud   = "123456789012345670"
	roleCloud2  = "123456789012345671"
	roleKansai  = "123456789012345672"
	roleUnknown = "123456789012345673"
)

func TestConfigureRoleHintsOptInAndValidation(t *testing.T) {
	const mapping = `{"123456789012345670":"topic:infrastructure","123456789012345671":"topic:infrastructure","123456789012345672":"region:kansai"}`
	for _, scenario := range []struct {
		name                 string
		enabled, ack, bridge bool
		config               string
		wantError            bool
	}{
		{"disabled legacy", false, false, false, "invalid stale config", false},
		{"no acknowledgement", true, false, true, mapping, true},
		{"bridge disabled", true, true, false, mapping, true},
		{"allowed", true, true, true, mapping, false},
		{"missing value", true, true, true, "", true},
		{"empty map", true, true, true, "{}", true},
		{"invalid ID", true, true, true, `{"member name":"topic:backend"}`, true},
		{"unknown facet", true, true, true, `{"123456789012345670":"topic:go"}`, true},
		{"invalid privacy field", true, true, true, `{"123456789012345670":"author_id:123"}`, true},
		{"nested value", true, true, true, `{"123456789012345670":["region:kansai"]}`, true},
		{"duplicate ID", true, true, true, `{"123456789012345670":"topic:backend","123456789012345670":"topic:frontend"}`, true},
		{"trailing JSON", true, true, true, mapping + ` {}`, true},
		{"not object", true, true, true, `[1,2]`, true},
		{"too large", true, true, true, strings.Repeat("x", 16385), true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			m, err := ConfigureRoleHints(scenario.enabled, scenario.ack, scenario.bridge, scenario.config)
			if (err != nil) != scenario.wantError {
				t.Fatalf("got error %v, want %v", err, scenario.wantError)
			}
			if err != nil {
				if strings.Contains(err.Error(), roleCloud) || strings.Contains(err.Error(), "author_id") {
					t.Fatal("private configuration escaped validation error")
				}
				return
			}
			if !scenario.enabled && m != nil {
				t.Fatal("disabled role hints unexpectedly got mapping")
			}
			if scenario.name == "allowed" {
				got := m.Hints([]string{roleUnknown, roleCloud, roleCloud2, roleKansai, roleKansai}, 1)
				want := []string{"region:kansai", "topic:infrastructure"}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("got %v, want %v", got, want)
				}
				got[0] = "bad"
				if gotAgain := m.Hints([]string{roleKansai}, 1); !reflect.DeepEqual(gotAgain, []string{"region:kansai"}) {
					t.Fatal("returned slice changed immutable mapping")
				}
				for _, count := range []int{0, 2, 5} {
					if hints := m.Hints([]string{roleCloud}, count); len(hints) != 0 {
						t.Fatalf("URL count %d produced hints", count)
					}
				}
				if hints := m.Hints([]string{roleUnknown}, 1); len(hints) != 0 {
					t.Fatal("unconfigured role produced a hint")
				}
			}
		})
	}
	// Distinct roles may map to the same hint, but the configuration itself is bounded.
	tooMany := make(map[string]string, 101)
	for i := 0; i < 101; i++ {
		tooMany[fmt.Sprintf("1234567890123%05d", i)] = "topic:backend"
	}
	raw, _ := json.Marshal(tooMany)
	if _, err := ConfigureRoleHints(true, true, true, string(raw)); err == nil {
		t.Fatal("unbounded mapping accepted")
	}
}

func TestShareWithHintsCanonicalPayloadAndSafeErrors(t *testing.T) {
	var calls atomic.Int32
	const target = "https://events.example.org/hackathon/1"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		var payload map[string]any
		if err = json.Unmarshal(body, &payload); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		want := map[string]any{"guild_id": testGuild, "channel_id": testChannel, "url": target, "hints": []any{"category:hackathon", "region:kansai", "topic:infrastructure"}}
		if !reflect.DeepEqual(payload, want) {
			t.Errorf("unexpected payload: %#v", payload)
		}
		if strings.Contains(string(body), roleCloud) || strings.Contains(string(body), roleKansai) {
			t.Error("raw role identifier in payload")
		}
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
	input := []string{"topic:infrastructure", "region:kansai", "category:hackathon", "region:kansai"}
	if err := client.ShareWithHints(context.Background(), testChannel, target, input); err != nil {
		t.Fatal(err)
	}
	if input[0] != "topic:infrastructure" {
		t.Fatal("caller input mutated")
	}
	for _, hints := range [][]string{{"topic:unknown"}, {roleCloud}, make([]string, 20)} {
		err := client.ShareWithHints(context.Background(), testChannel, target, hints)
		if err == nil || strings.Contains(err.Error(), roleCloud) || strings.Contains(err.Error(), target) {
			t.Fatalf("invalid hints accepted or leaked: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("%d HTTP calls, expected 1", calls.Load())
	}
}

func TestAllCanonicalHints(t *testing.T) {
	if len(canonicalRoleHints) != MaxRoleHints {
		t.Fatalf("role contract size %d, want %d", len(canonicalRoleHints), MaxRoleHints)
	}
	want := []string{
		"category:conference", "category:hackathon", "category:meetup", "support:yes",
		"topic:frontend", "topic:backend", "topic:infrastructure", "topic:mobile", "topic:security",
		"region:kansai", "region:kanto", "region:tokai", "region:kyushu", "region:hokkaido", "region:tohoku", "region:hokuriku_koshinetsu", "region:chugoku_shikoku", "region:overseas", "format:online",
	}
	got, err := normalizedHints(want)
	if err != nil || len(got) != len(want) {
		t.Fatalf("canonical contract rejected, got %v, error %v", got, err)
	}
}
