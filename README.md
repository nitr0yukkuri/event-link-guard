# Event Link Guard

A lightweight Discord security bot for event-sharing communities. The primary runtime is Go; `cloudflare/` contains a Cloudflare Workers and Durable Objects port. Focused on malicious URLs and message spam.

**Experimental MVP. URL and general spam actions default to monitor-only. Internship recruitment deletion is independently configurable. The Go and Workers runtimes have not been validated against a live Discord server or Google API.**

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
$env:URL_SCAN='true'
$env:DISCORD_GUILD_ID='YOUR_SERVER_ID'
$env:DISCORD_CHANNEL_IDS='EVENT_CHANNEL_ID'
$env:DISCORD_LOG_CHANNEL_ID='ADMIN_LOG_CHANNEL_ID'
$env:ACK_URL_SHARING='true'
$env:ENFORCE='false'
$env:SPAM_ENFORCE='false'
$env:INTERNSHIP_AD_ENFORCE='false'
go mod tidy
go test -race ./...
go run ./cmd/linkguard
```

Channel IDs can be comma separated. Optional SPAM_CHANNEL_IDS defaults to DISCORD_CHANNEL_IDS. The log channel must not be monitored. The app does not load .env automatically. Never commit credentials. A long-lived Discord Gateway connection is required; use the Go process or the Cloudflare Durable Object runtime. Internship ads are detected only when a message mentions インターン / internship and also contains recruitment language such as 募集, 応募, エントリー, 申込, 求人, 採用, recruit, or apply. `INTERNSHIP_AD_ENFORCE` defaults to `false`; set it to `true` only after reviewing the rule and choosing to enable deletion. It controls deletion of this targeted rule; `SPAM_ENFORCE` independently controls burst and repeat deletion. `URL_SCAN` defaults to `true`; set it to `false` to run internship and frequency moderation without a Google API key or sending URLs to Google. In that mode, set `SPAM_CHANNEL_IDS` to the channels to monitor.

## Free Cloudflare Workers deployment

`cloudflare/` is a Workers-only port. A Cron Trigger runs every minute and asks one SQLite-backed Durable Object to connect or reconnect to Discord Gateway. The Durable Object handles Gateway heartbeats, session resume, message moderation, Discord REST actions, and Google Safe Browsing checks. No Render service or external VM is needed.

The outbound Discord WebSocket cannot use Durable Object WebSocket hibernation, so its heartbeat timer keeps the object active. Cloudflare's Free plan currently includes 13,000 Durable Object GB-seconds and 100,000 requests per day. A continuously active 128 MB object is roughly 10,800 GB-seconds per day before overhead, leaving a modest margin. Incoming WebSocket messages receive 20:1 request billing; a busy server, storage use, or other Workers in the same account can consume the free allowance. On the Free plan, exceeding a quota causes operations to fail rather than charging overages. This is suitable to try for a small community, not a production uptime guarantee. Check current account usage before enabling enforcement. See [Durable Object pricing and limits](https://developers.cloudflare.com/durable-objects/platform/pricing/) and [outbound WebSocket lifecycle](https://developers.cloudflare.com/durable-objects/best-practices/websockets/).

Deploy from the repository's `cloudflare/` directory:

For Cloudflare Workers Builds, connect this repository, set the root directory to `cloudflare`, and select the branch containing this runtime as the production branch. Keep preview builds disabled until preview-specific bindings and secrets are configured.

1. Create a Cloudflare account on the Free plan and install Node.js.
2. Create a Discord application and bot. Enable Message Content Intent, invite it to the server, and grant only View Channel, Read Message History, Send Messages in the log channel, and Manage Messages where deletions are enabled.
3. Review the privacy notice above and notify members before enabling URL inspection.
4. Run `npm ci`, then `npx wrangler login` and `npm run deploy`. The first deploy is safe without credentials: `ACK_URL_SHARING` defaults to `false`, so the bot will remain disconnected.
5. In Worker Settings > Variables and Secrets, add `DISCORD_TOKEN`, `DISCORD_GUILD_ID`, `DISCORD_LOG_CHANNEL_ID`, and `SPAM_CHANNEL_IDS` for the internship-only mode. Set `URL_SCAN=false` and leave `GOOGLE_API_KEY` and `ACK_URL_SHARING` unset; this avoids sending message URLs to Google. To enable URL checks, also add `GOOGLE_API_KEY`, set `DISCORD_CHANNEL_IDS`, review the privacy notice, and set `ACK_URL_SHARING=true`. `ENFORCE` and `SPAM_ENFORCE` default to `false`; `INTERNSHIP_AD_ENFORCE` defaults to `false`; explicitly set `true` only after an observation period and review.
6. Use `npm test` for the local detection checks and `npx wrangler tail` to inspect runtime logs. Never put tokens in Git or this chat.

Worker settings must be present before the first successful connection. If configuration is incomplete, the bot stays disconnected and the scheduled check retries each minute. The Worker uses one Gateway connection and is intended for one small guild; it does not shard. Cloudflare may restart a Durable Object or miss a scheduled check, and Discord or Google outages, REST limits, and free quotas can leave moderation actions delayed or skipped.

The earlier Render + Cloudflare keepalive blueprint remains as an alternative in `render.yaml` and `keepalive/`, but is not required for the Workers-only setup.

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
