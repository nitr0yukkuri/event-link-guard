package moderation

import (
	"context"
	"errors"
	"event-link-guard/internal/guard"
	"event-link-guard/internal/spam"
	"testing"
)

type checker struct {
	verdict guard.Verdict
	calls   int
	urls    []string
	onCheck func(string)
}

func (c *checker) Check(_ context.Context, raw string) guard.Verdict {
	c.calls++
	c.urls = append(c.urls, raw)
	if c.onCheck != nil {
		c.onCheck(raw)
	}
	return c.verdict
}

type fakeAdapter struct {
	current Message
	readErr error
	reads   int
	deletes int
	audits  []Audit
}

func (f *fakeAdapter) Read(context.Context, Ref) (Message, error) {
	f.reads++
	return f.current, f.readErr
}
func (f *fakeAdapter) Delete(context.Context, Ref) error { f.deletes++; return nil }
func (f *fakeAdapter) Notify(_ context.Context, a Audit) error {
	f.audits = append(f.audits, a)
	return nil
}

func fixture(p Policy, verdict guard.Verdict) (*Service, *fakeAdapter, Message, *checker) {
	m := Message{Ref: Ref{ChannelID: "c", MessageID: "m"}, GuildID: "g", UserID: "u", Content: "https://example.com/event"}
	f := &fakeAdapter{current: m}
	c := &checker{verdict: verdict}
	s := New(Scope{GuildID: "g", URLChannels: map[string]bool{"c": true}, SpamChannels: map[string]bool{"c": true}}, p, f, f, c)
	return s, f, m, c
}

func TestCreateFilters(t *testing.T) {
	s, f, m, c := fixture(Policy{}, guard.NoMatch)
	ctx := context.Background()
	plain := m
	plain.Content = "hello"
	plain.MessageID = "plain"
	s.OnCreate(ctx, plain)
	bot := m
	bot.Automated = true
	s.OnCreate(ctx, bot)
	other := m
	other.GuildID = "other"
	s.OnCreate(ctx, other)
	if len(s.urls) != 0 || f.reads != 0 {
		t.Fatal("irrelevant event queued")
	}
	s.OnCreate(ctx, m)
	s.OnCreate(ctx, m)
	if len(s.urls) != 1 {
		t.Fatal("expected one job")
	}
	s.processURL(ctx, <-s.urls)
	if f.reads != 1 || c.calls != 1 || f.deletes != 0 || len(f.audits) != 0 {
		t.Fatal("unexpected inspection side effects")
	}
}

func TestCreateRefreshesQueuedMessageBeforeInspection(t *testing.T) {
	for _, tc := range []struct {
		name, currentContent string
		readErr              error
		wantCalls            int
		wantURL              string
	}{
		{name: "edited to remove URL", currentContent: "hello", wantCalls: 0},
		{name: "edited URL", currentContent: "https://example.com/new", wantCalls: 1, wantURL: "https://example.com/new"},
		{name: "deleted before processing", readErr: errors.New("not found"), wantCalls: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, m, c := fixture(Policy{}, guard.NoMatch)
			f.current.Content = tc.currentContent
			f.readErr = tc.readErr
			s.OnCreate(context.Background(), m)
			if len(s.urls) != 1 {
				t.Fatal("expected URL job")
			}
			s.processURL(context.Background(), <-s.urls)
			if f.reads != 1 || c.calls != tc.wantCalls {
				t.Fatalf("reads=%d checker calls=%d", f.reads, c.calls)
			}
			if tc.wantURL != "" && (len(c.urls) != 1 || c.urls[0] != tc.wantURL) {
				t.Fatalf("checked URLs %v; want %q", c.urls, tc.wantURL)
			}
			if len(f.audits) != 0 || f.deletes != 0 {
				t.Fatal("stale or deleted message caused an action")
			}
		})
	}
}

func TestURLPolicyAndRecheck(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		verdict                guard.Verdict
		enforce, changed       bool
		reads, deletes, audits int
	}{
		{"monitor", guard.Threat, false, false, 1, 0, 1},
		{"unknown", guard.Unknown, true, false, 1, 0, 1},
		{"confirmed", guard.Threat, true, false, 2, 1, 1},
		{"changed", guard.Threat, true, true, 2, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, m, c := fixture(Policy{EnforceURL: tc.enforce}, tc.verdict)
			if tc.changed {
				c.onCheck = func(string) { f.current.Content = "edited" }
			}
			s.processURL(context.Background(), urlJob{message: m})
			if f.reads != tc.reads || f.deletes != tc.deletes || len(f.audits) != tc.audits {
				t.Fatalf("unexpected actions: %+v", f)
			}
		})
	}
}

func TestEditRefresh(t *testing.T) {
	s, f, m, c := fixture(Policy{}, guard.NoMatch)
	s.OnEdit(context.Background(), m.GuildID, m.Ref)
	s.processURL(context.Background(), <-s.urls)
	if f.reads != 1 || c.calls != 1 || f.deletes != 0 {
		t.Fatal("expected one fresh URL inspection")
	}
}

func TestSpamPolicy(t *testing.T) {
	for _, enforce := range []bool{false, true} {
		s, f, m, _ := fixture(Policy{EnforceSpam: enforce}, guard.NoMatch)
		s.processSpam(context.Background(), spamJob{message: m, result: spam.Result{Reason: spam.Burst, Count: 6, Alert: true}})
		if (f.deletes == 1) != enforce || len(f.audits) != 1 || f.reads != 0 {
			t.Fatalf("unexpected actions: %+v", f)
		}
	}
	for _, enforce := range []bool{false, true} {
		s, f, m, _ := fixture(Policy{EnforceSpam: false, EnforceInternshipAd: enforce}, guard.NoMatch)
		f.current.Content = "インターン募集 応募はこちら"
		s.processSpam(context.Background(), spamJob{message: m, result: spam.Result{Reason: spam.InternshipAd, Count: 1, Alert: true}})
		wantReads := 0
		if enforce {
			wantReads = 1
		}
		if (f.deletes == 1) != enforce || len(f.audits) != 1 || f.reads != wantReads {
			t.Fatalf("internship policy enforcement=%v, unexpected actions: %+v", enforce, f)
		}
	}
}

func TestInternshipDeletionRechecksCurrentMessage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mutate     func(*Message)
		readErr    error
		wantDelete bool
	}{
		{name: "still an internship ad", wantDelete: true},
		{name: "edited to benign content", mutate: func(m *Message) { m.Content = "インターンの思い出" }},
		{name: "author changed", mutate: func(m *Message) { m.UserID = "another-user" }},
		{name: "guild changed", mutate: func(m *Message) { m.GuildID = "another-guild" }},
		{name: "automated author", mutate: func(m *Message) { m.Automated = true }},
		{name: "message unavailable", readErr: errors.New("not found")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f, m, _ := fixture(Policy{EnforceInternshipAd: true}, guard.NoMatch)
			f.current.Content = "インターン募集 応募はこちら"
			if tc.mutate != nil {
				tc.mutate(&f.current)
			}
			f.readErr = tc.readErr
			s.processSpam(context.Background(), spamJob{message: m, result: spam.Result{Reason: spam.InternshipAd, Count: 1, Alert: true}})
			if f.reads != 1 || (f.deletes == 1) != tc.wantDelete || len(f.audits) != 1 {
				t.Fatalf("unexpected actions: %+v", f)
			}
		})
	}
}
