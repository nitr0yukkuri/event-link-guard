package main

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

const (
	guildID    = "10000000000000001"
	channelID  = "10000000000000002"
	operatorID = "10000000000000003"
	logID      = "10000000000000004"
	otherID    = "10000000000000005"
	secret     = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	publicURL  = "https://event.example.org/hackathon/1"
)

func TestCanonicalShareConfig(t *testing.T) {
	base := map[string]string{
		"CANONICAL_SHARE_ENABLED":      "true",
		"ACK_OPERATOR_ONLY_SHARING":    "true",
		"CANONICAL_SHARE_URL":          "https://ingress.example.org/share",
		"CANONICAL_SHARE_TOKEN":        secret,
		"CANONICAL_SHARE_CHANNEL_IDS":  channelID,
		"CANONICAL_SHARE_OPERATOR_IDS": operatorID,
		"COMMUNITY_SHARE_URL":          "https://legacy.example.org/share",
		"COMMUNITY_SHARE_TOKEN":        "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"ACK_COMMUNITY_SHARING":        "true",
	}
	for _, tc := range []struct {
		name, key, value string
		wantError        bool
		active           bool
	}{
		{"valid", "", "", false, true},
		{"disabled", "CANONICAL_SHARE_ENABLED", "false", false, false},
		{"no ack", "ACK_OPERATOR_ONLY_SHARING", "", true, false},
		{"no operators", "CANONICAL_SHARE_OPERATOR_IDS", "", true, false},
		{"invalid operators", "CANONICAL_SHARE_OPERATOR_IDS", operatorID + ",*", true, false},
		{"empty operator", "CANONICAL_SHARE_OPERATOR_IDS", operatorID + ",", true, false},
		{"no channels", "CANONICAL_SHARE_CHANNEL_IDS", "", true, false},
		{"unmonitored", "CANONICAL_SHARE_CHANNEL_IDS", otherID, true, false},
		{"log channel", "CANONICAL_SHARE_CHANNEL_IDS", logID, true, false},
		{"legacy coexistence", "COMMUNITY_SHARE_ENABLED", "true", true, false},
		{"reused legacy endpoint", "CANONICAL_SHARE_URL", "https://legacy.example.org/share", true, false},
		{"legacy case alias", "CANONICAL_SHARE_URL", "https://LEGACY.example.org/share", true, false},
		{"legacy default port alias", "CANONICAL_SHARE_URL", "https://legacy.example.org:443/share", true, false},
		{"legacy terminal dot alias", "CANONICAL_SHARE_URL", "https://legacy.example.org./share", true, false},
		{"encoded path", "CANONICAL_SHARE_URL", "https://ingress.example.org/%73hare", true, false},
		{"empty query", "CANONICAL_SHARE_URL", "https://ingress.example.org/share?", true, false},
		{"legacy encoded endpoint", "COMMUNITY_SHARE_URL", "https://INGRESS.example.org:443/%73hare", true, false},
		{"reused legacy token", "CANONICAL_SHARE_TOKEN", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", true, false},
		{"no canonical token", "CANONICAL_SHARE_TOKEN", "", true, false},
		{"no canonical endpoint", "CANONICAL_SHARE_URL", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			get := func(k string) string {
				if k == tc.key {
					return tc.value
				}
				return base[k]
			}
			got, err := loadShareConfig(get, guildID, logID, map[string]bool{channelID: true, logID: true})
			if (err != nil) != tc.wantError || (got.client != nil) != tc.active {
				t.Fatalf("unexpected config result: active=%t err=%v", got.client != nil, err)
			}
			if tc.active && (!got.operators[operatorID] || got.operators[otherID] || !got.channels[channelID]) {
				t.Fatal("wrong allowlist")
			}
		})
	}
}

func TestLegacyShareConfigUnchanged(t *testing.T) {
	legacy := map[string]string{"COMMUNITY_SHARE_ENABLED": "true", "ACK_COMMUNITY_SHARING": "true", "COMMUNITY_SHARE_URL": "https://legacy.example.org/share", "COMMUNITY_SHARE_TOKEN": secret, "COMMUNITY_SHARE_CHANNEL_IDS": channelID, "CANONICAL_SHARE_OPERATOR_IDS": "ignored"}
	got, err := loadShareConfig(func(k string) string { return legacy[k] }, guildID, logID, map[string]bool{channelID: true})
	if err != nil || got.client == nil || got.operators != nil || !got.channels[channelID] {
		t.Fatalf("legacy mode changed: %v", err)
	}
}

func TestOperatorMessageEligibility(t *testing.T) {
	for _, tc := range []struct {
		name    string
		modify  func(*discordgo.Message)
		allowed bool
	}{
		{"valid", func(_ *discordgo.Message) {}, true},
		{"repeat same URL", func(m *discordgo.Message) { m.Content += " " + publicURL }, true},
		{"other channel", func(m *discordgo.Message) { m.ChannelID = otherID }, false},
		{"other guild", func(m *discordgo.Message) { m.GuildID = otherID }, false},
		{"nonoperator", func(m *discordgo.Message) { m.Author.ID = otherID }, false},
		{"missing author", func(m *discordgo.Message) { m.Author = nil }, false},
		{"bot", func(m *discordgo.Message) { m.Author.Bot = true }, false},
		{"system", func(m *discordgo.Message) { m.Author.System = true }, false},
		{"webhook", func(m *discordgo.Message) { m.WebhookID = otherID }, false},
		{"nondefault", func(m *discordgo.Message) { m.Type = discordgo.MessageType(1) }, false},
		{"no URL", func(m *discordgo.Message) { m.Content = "text" }, false},
		{"multiple URLs", func(m *discordgo.Message) { m.Content += " https://event.example.org/hackathon/2" }, false},
		{"adjacent markdown", func(m *discordgo.Message) {
			m.Content = "[A](https://event.example.org/a)[B](https://event.example.org/b)"
		}, false},
		{"nested URL", func(m *discordgo.Message) { m.Content = "https://event.example.org/a/HTTPS://event.example.org/b" }, false},
		{"adjacent host URL", func(m *discordgo.Message) { m.Content = "https://event.example.orghttps://event.example.org/a" }, false},
		{"comma adjacent URL", func(m *discordgo.Message) { m.Content = "https://event.example.org/a,https://event.example.org/b" }, false},
		{"encoded nested URL", func(m *discordgo.Message) {
			m.Content = "https://event.example.org/a/https%3a%2f%2fevent.example.org/b"
		}, false},
		{"private URL", func(m *discordgo.Message) { m.Content += "?token=private" }, false},
		{"http", func(m *discordgo.Message) { m.Content = "http://event.example.org/hackathon/1" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &discordgo.Message{GuildID: guildID, ChannelID: channelID, Author: &discordgo.User{ID: operatorID}, Content: publicURL, Type: discordgo.MessageTypeDefault}
			tc.modify(m)
			got := operatorShareURL(m, guildID, map[string]bool{channelID: true}, map[string]bool{operatorID: true})
			if tc.allowed && got != publicURL || !tc.allowed && got != "" {
				t.Fatal("unexpected eligibility")
			}
		})
	}
	if operatorShareURL(nil, guildID, nil, nil) != "" {
		t.Fatal("nil message accepted")
	}
}
