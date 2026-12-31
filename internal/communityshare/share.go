package communityshare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"event-link-guard/internal/guard"
)

var (
	snowflake = regexp.MustCompile(`^\d{17,22}$`)
	token     = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)
)

const maxResponseBytes = 1024

type requestBody struct {
	GuildID   string   `json:"guild_id"`
	ChannelID string   `json:"channel_id"`
	URL       string   `json:"url"`
	Hints     []string `json:"hints,omitempty"`
}

type acceptedResponse struct {
	Accepted bool `json:"accepted"`
}

// Client sends an allowlisted channel ID, a public HTTPS URL, and optionally
// canonical classification hints to the community ingress. It never accepts
// or retains a message, author object, or role ID.
type Client struct {
	endpoint string
	token    string
	guildID  string
	channels map[string]struct{}
	http     *http.Client
}

func New(endpoint, secret, guildID string, channelIDs []string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "/share" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid community share endpoint")
	}
	if !token.MatchString(secret) || !snowflake.MatchString(guildID) {
		return nil, errors.New("invalid community share credentials")
	}
	if len(channelIDs) == 0 {
		return nil, errors.New("community share channels are required")
	}
	channels := make(map[string]struct{}, len(channelIDs))
	for _, id := range channelIDs {
		if !snowflake.MatchString(id) {
			return nil, errors.New("invalid community share channel")
		}
		channels[id] = struct{}{}
	}
	return &Client{
		endpoint: endpoint,
		token:    secret,
		guildID:  guildID,
		channels: channels,
		http: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (c *Client) Share(ctx context.Context, channelID, rawURL string) error {
	return c.ShareWithHints(ctx, channelID, rawURL, nil)
}

func (c *Client) ShareWithHints(ctx context.Context, channelID, rawURL string, hints []string) error {
	if c == nil || c.http == nil || c.endpoint == "" || c.token == "" || c.guildID == "" {
		return errors.New("community sharing is unavailable")
	}
	if _, ok := c.channels[channelID]; !ok {
		return errors.New("channel is not enabled for community sharing")
	}
	publicURL, ok := guard.PublicURL(rawURL)
	if !ok || publicURL != rawURL {
		return errors.New("unsupported community share URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return errors.New("community share URL must use HTTPS")
	}
	normalized, err := normalizedHints(hints)
	if err != nil {
		return err
	}
	body, err := json.Marshal(requestBody{GuildID: c.guildID, ChannelID: channelID, URL: rawURL, Hints: normalized})
	if err != nil {
		return errors.New("could not encode community share")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not create community share request")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("community share request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("community share endpoint returned HTTP %d", resp.StatusCode)
	}
	var result acceptedResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&result); err != nil || !result.Accepted {
		return errors.New("community share endpoint did not accept the URL")
	}
	return nil
}
