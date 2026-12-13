# Event Link Guard

A lightweight Discord security bot written in Go for event-sharing communities. Focused on malicious URLs and message spam.

**v0.2 — experimental MVP. Monitor-only by default. Not yet validated against a live Discord server or Google API.**

## Features

- Inspect explicit HTTP(S) links in new and edited messages with Google Safe Browsing v5.
- No direct requests to posted destinations or redirect resolution.
- Per-user sliding-window spam detection across configured channels.
- Independent bounded queues for URL inspection and spam actions.
- Optional message deletion, private moderation logs, no automatic bans, timeouts or reaction monitoring.

| Spam rule | Initial threshold |
| --- | --- |
| Message burst | 6 messages within 5 seconds |
| Repeated text | 4 normalized identical messages within 20 seconds |
| Repeated URL | 4 distinct messages containing the same URL within 30 seconds |

## Setup

1. Install a currently supported Go version (module requires Go 1.23+).
2. Create a bot at https://discord.com/developers/applications and enable Message Content Intent.
3. Grant View Channel and Read Message History for monitored channels; grant Manage Messages only if deletion is enabled. Grant View Channel and Send Messages for the private log channel. Administrator is not required.
4. Enable Google Safe Browsing API and create an API-restricted key.
5. Read the privacy notice below and inform community members before enabling URL inspection.

PowerShell:

```powershell
$env:DISCORD_TOKEN='YOUR_BOT_TOKEN'
$env:GOOGLE_API_KEY='YOUR_API_KEY'
$env:DISCORD_GUILD_ID='YOUR_SERVER_ID'
$env:DISCORD_CHANNEL_IDS='EVENT_CHANNEL_ID'
$env:DISCORD_LOG_CHANNEL_ID='ADMIN_LOG_CHANNEL_ID'
$env:ACK_URL_SHARING='true'
$env:ENFORCE='false'
$env:SPAM_ENFORCE='false'
go mod tidy
go test -race ./...
go run ./cmd/linkguard
```

Channel IDs can be comma separated. Optional SPAM_CHANNEL_IDS defaults to DISCORD_CHANNEL_IDS. The log channel must not be monitored. The app does not load .env automatically. Never commit credentials. A continuously running host is needed.

## Privacy and limitations

This prototype sends eligible full URLs to Google Safe Browsing, which may use and share submitted information. It is for noncommercial use only. Do not monitor private channels. Notify members explicitly before setting ACK_URL_SHARING=true. Query strings, fragments, credentials, IP literals, selected private/share links and shorteners are skipped, but secrets in paths may still be transmitted. Never post confidential or restricted URLs in monitored channels. A future hash-based implementation is planned.

NO_MATCH means no known threat was returned, not that a link is safe. UNKNOWN retains the message and notifies moderators. THREAT_MATCH only deletes when ENFORCE=true; the message is fetched again before deletion, though edit/delete races remain possible.

Spam detection hashes normalized text and URL keys in memory; hashes are not an anonymity guarantee. History is bounded (1024 users, 64 messages per user, 8 URL keys per message). Alerts are throttled per user for 30 seconds. SPAM_ENFORCE=true deletes only the triggering message. Edits do not count as new messages. Bots and webhooks are excluded. Attachments and stickers count as messages, not reactions.

Explicit HTTP(S) extraction does not reproduce Discord's renderer. Bare domains, Unicode hosts, shortener targets, some Markdown, coordinated raids and unconfigured channels/threads may be missed. Bounded queues, outages, REST rate limits and restarts may cause detection or action gaps. Use Discord AutoMod and slow mode as complementary controls. No automatic ban or timeout. Start in monitor-only mode and tune thresholds before enabling deletion.

Example member notice (Japanese):

> 公開イベント共有チャンネルでは、フィッシング等の対策として投稿された公開URLをGoogle Safe Browsingに照会する場合があります。Googleは送信情報を利用し、第三者と共有する場合があります。個人情報・限定公開リンク・認証トークンを含むURLは投稿しないでください。検知の正確性・網羅性は保証されません。危険な可能性のあるリンクは管理者確認や削除の対象になる場合があります。Advisory provided by Google: https://developers.google.com/safe-browsing/v4/advisory

## Verification

- Local URL inspection and spam detector unit tests, race detector and go vet passed for internal packages.
- Full application build, live Gateway integration and live Google API requests remain unverified. go.sum has not yet been generated in the restricted development environment.
- Before production: integration tests, URL fuzz tests, dependency security review, load tests, privacy-preserving threat lookup and alert aggregation.

## References

- https://developers.google.com/safe-browsing/reference/rest/v5/urls/search
- https://developers.google.com/safe-browsing/reference/Appropriate.Usage
- https://developers.google.com/safe-browsing/terms
- https://discord.com/developers/docs/intro

## License

MIT

## Optional community website bridge
Disabled by default. Inform members and obtain permission for official event URLs in explicitly selected public-event channels to be used by the community website. Set `ACK_COMMUNITY_WEB_SHARING=true`, `COMMUNITY_SHARE_ENABLED=true`, `COMMUNITY_SHARE_ENDPOINT` (trusted HTTPS `/share` receiver), a dedicated 32-byte-or-longer random base64url `COMMUNITY_SHARE_TOKEN`, and `COMMUNITY_SHARE_CHANNEL_IDS` (subset of monitored channels). Only explicit public HTTPS links in NO_MATCH messages are forwarded; this is not a safety guarantee. Receiver also checks exact guild/channel and allowlisted official paths. No author, message ID or message body is sent. No direct request to posted destinations. The independent 64-entry queue is best-effort: full queues, failures, restarts and rate limits can lose candidates; re-share or use the existing review workflow. No backfill, no automatic publication. Message removal does not automatically revoke a historical share; the website operator handles corrections/unpublication. Existing moderation defaults are unchanged. The website receiver is implemented in [event-community-lp PR #68](https://github.com/nitr0yukkuri/event-community-lp/pull/68). Live configuration and consent are not included.

Before forwarding, the bot refetches the inspected message and skips sharing if it is missing, edited, or has a different author. This check has a six-second timeout. Discord can still change after the check; operators must verify official information and handle corrections or withdrawals.

A transient network error or eligible 5xx response is retried once after a short delay. A 429 is retried at most once only when it supplies a valid Retry-After of at most 60 seconds. Delays over two seconds use a separate in-memory queue of at most 64 retries; due retries are spaced by at least two seconds so waiting does not block new shares or release the entire burst at once. Each attempt refetches the Discord message. Authentication failures and longer or unspecified rate limits are not retried. Rate limits can still reject the second attempt; full queues, cancellation and restarts can lose jobs. This is not durable delivery, and the Discord SDK may still wait inside its rate-limit bucket independently of context.
