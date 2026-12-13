package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"event-link-guard/internal/share"
	"github.com/bwmarrin/discordgo"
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
