package config

import (
	"event-link-guard/internal/spam"
	"testing"
)

func setValidEnvironment(t *testing.T) {
	t.Helper()
	for key, value := range map[string]string{
		"DISCORD_TOKEN":          "bot-token",
		"GOOGLE_API_KEY":         "google-key",
		"DISCORD_GUILD_ID":       "123",
		"DISCORD_CHANNEL_IDS":    "789",
		"SPAM_CHANNEL_IDS":       "",
		"DISCORD_LOG_CHANNEL_ID": "456",
		"URL_SCAN":               "",
		"ACK_URL_SHARING":        "true",
		"ENFORCE":                "false",
		"SPAM_ENFORCE":           "false",
		"INTERNSHIP_AD_ENFORCE":  "",
	} {
		t.Setenv(key, value)
	}
}

func TestLoadDefaultsInternshipDeletionOff(t *testing.T) {
	setValidEnvironment(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Policy.EnforceInternshipAd {
		t.Fatal("internship deletion must default to disabled")
	}
	if c.Policy.Spam(spam.Result{Reason: spam.InternshipAd, Alert: true}).Delete {
		t.Fatal("default policy deletes a matched message")
	}
	if !c.Scope.URLChannels["789"] || !c.Scope.SpamChannels["789"] {
		t.Fatalf("expected URL and spam channels to default from DISCORD_CHANNEL_IDS: %+v", c.Scope)
	}
}

func TestLoadInternshipOnlyWithoutURLSharing(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("URL_SCAN", "false")
	t.Setenv("DISCORD_CHANNEL_IDS", "")
	t.Setenv("SPAM_CHANNEL_IDS", "789")
	t.Setenv("ACK_URL_SHARING", "false")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Scope.URLChannels) != 0 || !c.Scope.SpamChannels["789"] {
		t.Fatalf("unexpected channel scope: %+v", c.Scope)
	}
	if c.Policy.EnforceInternshipAd {
		t.Fatal("internship deletion must default to disabled")
	}
}

func TestInternshipDeletionRequiresExplicitOptIn(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("INTERNSHIP_AD_ENFORCE", "true")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.Policy.EnforceInternshipAd {
		t.Fatal("explicit opt-in was ignored")
	}
	t.Setenv("INTERNSHIP_AD_ENFORCE", "invalid")
	if _, err := Load(); err == nil {
		t.Fatal("invalid flag accepted")
	}
}
