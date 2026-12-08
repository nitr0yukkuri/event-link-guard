# Event Link Guard

A lightweight Discord security bot written in Go for event-sharing communities. Focused on malicious URLs and message spam.

**v0.2 — experimental MVP. URL and general spam actions default to monitor-only. The Render hobby blueprint enables targeted internship-ad deletion. Not yet validated against a live Discord server or Google API.**

## Features

- Inspect explicit HTTP(S) links in new and edited messages with Google Safe Browsing v5.
- No direct requests to posted destinations or redirect resolution.
- Per-user sliding-window spam detection across configured channels.
- Independent bounded queues for URL inspection and spam actions.
- Targeted detection of internship recruitment posts, optional deletion, private moderation logs, no automatic bans, timeouts or reaction monitoring.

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
$env:INTERNSHIP_AD_ENFORCE='true'
go mod tidy
go test -race ./...
go run ./cmd/linkguard
```

Channel IDs can be comma separated. Optional SPAM_CHANNEL_IDS defaults to DISCORD_CHANNEL_IDS. The log channel must not be monitored. The app does not load .env automatically. Never commit credentials. A continuously running host is needed. Internship ads are detected only when a message mentions インターン / internship and also contains recruitment language such as 募集, 応募, エントリー, 申込, 求人, 採用, recruit, or apply. `INTERNSHIP_AD_ENFORCE` controls deletion of this targeted rule; `SPAM_ENFORCE` independently controls burst and repeat deletion.

## Free hobby deployment (Render + Cloudflare)

`render.yaml` defines a free Render web service in Singapore with a private-purpose `/healthz` endpoint. Render's free web service sleeps without inbound traffic, so `keepalive/worker.mjs` uses a free Cloudflare Cron Trigger every five minutes to ping it. Deploy the Render Blueprint first, then deploy the Worker from `keepalive/` with Wrangler and set `RENDER_HEALTH_URL` to the Render service's HTTPS URL ending in `/healthz` (`npx wrangler secret put RENDER_HEALTH_URL`).

During the Render Blueprint setup, enter the Discord token, Google API key, server/channel IDs, and `ACK_URL_SHARING` in Render; never add credentials to Git. Set `ACK_URL_SHARING=true` only after reviewing the privacy notice and informing members. URL threat deletion and general burst/repeat deletion start disabled. The targeted internship recruitment rule starts enabled as requested; it matches internship terms together with explicit recruitment or application language. Set `INTERNSHIP_AD_ENFORCE=false` if the server needs a review period before deletion.

This is a hobby setup, not a production uptime guarantee. Render grants 750 free instance-hours per workspace per month, shared with other free services, and may restart or suspend free services; the keepalive Worker can also miss a scheduled run. If a payment method is attached, usage beyond free allowances can incur charges. Check workspace usage and billing before deployment. See [Render free-tier limits](https://render.com/docs/free) and [Cloudflare Cron Triggers](https://developers.cloudflare.com/workers/configuration/cron-triggers/).

## Privacy and limitations

This prototype sends eligible full URLs to Google Safe Browsing, which may use and share submitted information. It is for noncommercial use only. Do not monitor private channels. Notify members explicitly before setting ACK_URL_SHARING=true. Query strings, fragments, credentials, IP literals, selected private/share links and shorteners are skipped, but secrets in paths may still be transmitted. Never post confidential or restricted URLs in monitored channels. A future hash-based implementation is planned.

NO_MATCH means no known threat was returned, not that a link is safe. UNKNOWN retains the message and notifies moderators. THREAT_MATCH only deletes when ENFORCE=true; the message is fetched again before deletion, though edit/delete races remain possible.

Spam detection hashes normalized text and URL keys in memory; hashes are not an anonymity guarantee. History is bounded (1024 users, 64 messages per user, 8 URL keys per message). Alerts are throttled per user for 30 seconds. SPAM_ENFORCE=true deletes only the triggering message. Edits do not count as new messages. Bots and webhooks are excluded. Attachments and stickers count as messages, not reactions.

Explicit HTTP(S) extraction does not reproduce Discord's renderer. Bare domains, Unicode hosts, shortener targets, some Markdown, coordinated raids and unconfigured channels/threads may be missed. Internship-ad detection uses a small keyword heuristic and may miss paraphrases or match a discussion that also contains recruitment language; review audit logs and tune before broad rollout. Bounded queues, outages, REST rate limits and restarts may cause detection or action gaps. Use Discord AutoMod and slow mode as complementary controls. No automatic ban or timeout. URL and frequency-based deletion remain disabled by default.

Example member notice (Japanese):

> 公開イベント共有チャンネルでは、フィッシング等の対策として投稿された公開URLをGoogle Safe Browsingに照会する場合があります。Googleは送信情報を利用し、第三者と共有する場合があります。個人情報・限定公開リンク・認証トークンを含むURLは投稿しないでください。検知の正確性・網羅性は保証されません。危険な可能性のあるリンクは管理者確認や削除の対象になる場合があります。Advisory provided by Google: https://developers.google.com/safe-browsing/v4/advisory

## Architecture

Lightweight hexagonal architecture (Ports and Adapters), event-driven modular monolith.

- `internal/moderation`: use cases, policy, ports, bounded workers.
- `internal/guard`, `internal/spam`: detection logic, independent of Discord.
- `internal/adapter/discord`: inbound Gateway and outbound REST adapter.
- `internal/adapter/safebrowsing`: threat checker implementation.
- `internal/config`: environment configuration; invalid boolean values are rejected.
- `cmd/linkguard`: composition root.

See [ADR 0001](docs/adr/0001-hexagonal-architecture.md). Message creates without URLs avoid REST lookup. URL-bearing creates and edit events are refreshed by the worker before inspection, so queued Gateway snapshots are never sent to Safe Browsing. REST requests use timeouts and do not retry rate limits automatically; failures are logged. Queues are best effort.

## Verification

- CI runs `go mod tidy`, `go vet ./...`, `go test -race ./...` and `go build ./cmd/linkguard`.
- Live Gateway integration and live Google API requests remain unverified.
- Before production: integration tests, URL fuzz tests, dependency security review, load tests, privacy-preserving threat lookup and alert aggregation.

## References

- https://developers.google.com/safe-browsing/reference/rest/v5/urls/search
- https://developers.google.com/safe-browsing/reference/Appropriate.Usage
- https://developers.google.com/safe-browsing/terms
- https://discord.com/developers/docs/intro

## License

MIT
