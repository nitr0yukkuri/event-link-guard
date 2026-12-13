package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"event-link-guard/internal/share"
	"github.com/bwmarrin/discordgo"
	"testing"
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
