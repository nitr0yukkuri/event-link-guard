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

1. Install Go 1.27.5 (the exact supported release used by the `go.mod` requirement, CI and pinned Docker build image).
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
go mod tidy -diff
go mod verify
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
go test -race ./...
go run ./cmd/linkguard
```

Channel IDs can be comma separated. Optional SPAM_CHANNEL_IDS defaults to DISCORD_CHANNEL_IDS. The log channel must not be monitored. The app does not load .env automatically. Never commit credentials. A continuously running host is needed.

## Build toolchain and vulnerability checks

As of 2027-01-01, [Go release policy and history](https://go.dev/doc/devel/release) lists supported Go 1.27.5 and 1.26.12, including security fixes. Go 1.25 is outside the supported release window. The CI previously selected `stable` while the Docker builder selected `golang:1.25-alpine`. The module, CI and the [official multi-architecture Docker builder](https://hub.docker.com/_/golang) now use one exact patch release; CI rejects a mismatched builder version and checks module reproducibility. `GOTOOLCHAIN=local` prevents silent compiler switching in both builds. The image index digest is pinned, including Linux amd64 and arm64 entries, and the final distroless image is unchanged.

For the unchanged pre-update source (`3461b22c`), a local source scan using [`govulncheck` v1.11.0](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) and the [official Go vulnerability database](https://vuln.go.dev) reported 39 reachable standard-library vulnerabilities under the local Go 1.25.0 compiler (exit 3), and 0 reachable vulnerabilities under Go 1.27.5 (exit 0). The latter still reports 25 vulnerabilities in required but uncalled modules. These are symbol-level static findings, not an exploit reproduction, deployment audit or proof that all dependencies are safe. The local Go 1.25.0 comparison is not a measurement of the floating Docker image or any deployed binary. A separate static Linux/amd64 build retaining symbols (`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath`) also reported 0 symbol-level findings and 24 required-module-only findings (exit 0). The production-shaped stripped build (`-ldflags="-s -w"`) instead reported 24 x/crypto findings (exit 3). [Govulncheck documents](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck#hdr-Limitations) its conservative fallback to all dependencies when symbols are unavailable; the symbol-retaining build did not contain SSH symbols. We do not claim the stripped build is clean, suppress its findings, or treat the report as proof that unreachable symbols are exploitable. The runtime dependency versions are intentionally unchanged; module-only hygiene is a separate review.

CI runs a pinned source scanner against the official database, followed by race tests, normal build, the symbol-retaining static binary scan and local container build. Both scan gates must succeed. The Docker builder independently verifies its actual compiler version against go.mod before compilation. Recheck the supported releases and scanner when updating the toolchain; update go.mod, CI and Docker tag/digest together, then retest before a separately approved deployment. CI does not push the image or modify a running bot.

## Privacy and limitations

This prototype sends eligible full URLs to Google Safe Browsing, which may use and share submitted information. It is for noncommercial use only. Do not monitor private channels. Notify members explicitly before setting ACK_URL_SHARING=true. Query strings, fragments, credentials, IP literals, selected private/share links and shorteners are skipped, but secrets in paths may still be transmitted. Never post confidential or restricted URLs in monitored channels. A future hash-based implementation is planned.

NO_MATCH means no known threat was returned, not that a link is safe. UNKNOWN retains the message and notifies moderators. THREAT_MATCH only deletes when ENFORCE=true; the message is fetched again before deletion, though edit/delete races remain possible.

Spam detection hashes normalized text and URL keys in memory; hashes are not an anonymity guarantee. History is bounded (1024 users, 64 messages per user, 8 URL keys per message). Alerts are throttled per user for 30 seconds. SPAM_ENFORCE=true deletes only the triggering message. Edits do not count as new messages. Bots and webhooks are excluded. Attachments and stickers count as messages, not reactions.

Explicit HTTP(S) extraction does not reproduce Discord's renderer. Bare domains, Unicode hosts, shortener targets, some Markdown, coordinated raids and unconfigured channels/threads may be missed. Bounded queues, outages, REST rate limits and restarts may cause detection or action gaps. Use Discord AutoMod and slow mode as complementary controls. No automatic ban or timeout. Start in monitor-only mode and tune thresholds before enabling deletion.

## Optional community event sharing bridge

The bridge is disabled by default. When explicitly enabled, it inspects only new messages in `COMMUNITY_SHARE_CHANNEL_IDS`, which must also be in `DISCORD_CHANNEL_IDS`. It skips bots, webhooks and system messages. It sends at most five explicit HTTPS URLs per message; a message with more than five URLs is skipped. Each request contains only `{guild_id, channel_id, url}` and goes to the configured HTTPS community ingress. The bridge does not send the message body, author, message ID or attachments. It does not backfill history or process edits. The ingress applies its own exact guild/channel and official-source allowlists, deduplicates URLs and creates an unpublished review candidate. A moderator must review and approve each event.

The URL queue is in memory and bounded to 128 items. Queue overflow, network failure and ingress rate limits can drop a share; the bot logs only a generic failure, and the URL can be shared again. The ingress never receives a Discord user ID or message ID.

The current community ingress stores a canonical URL record for deduplication and publication checks. It has a 10,000-record capacity limit and no automatic expiry; deleting or editing the Discord post does not delete that record. An operator must remove it from the community service when requested. This bridge does not configure or perform retention cleanup.

Before enabling, confirm the selected channels, source rules and member notice. Set `COMMUNITY_SHARE_ENABLED=true` and `ACK_COMMUNITY_SHARING=true`, provide `COMMUNITY_SHARE_URL` as the exact HTTPS `/share` endpoint, store the 43–128 character URL-safe bearer token in the bot host's secret store, and set the allowed channel IDs. Keep the token out of Git and chat. `ACK_COMMUNITY_SHARING=true` is a deliberate startup gate; no notice is assumed from a channel name alone.

Suggested notice:

> このチャンネルの新着投稿に含まれる公開HTTPS URLをイベント候補の確認用として運営用サービスへ送ります。受信側は公式ホストの個別イベントページと確認できたURLだけを候補化します。投稿本文・投稿者・メッセージIDはそのサービスへ送りません。受信側は正規化したURLを重複判定と掲載確認のために保存し、現在は自動期限がありません。Discord上の投稿を削除してもURL記録は消えず、運営者への連絡で削除します。候補は運営者が公式情報を確認してから掲載します。個人情報、認証付きURL、限定公開リンクは投稿しないでください。訂正・撤回は運営者へ連絡してください。

Example member notice (Japanese):

> 公開イベント共有チャンネルでは、フィッシング等の対策として投稿された公開URLをGoogle Safe Browsingに照会する場合があります。Googleは送信情報を利用し、第三者と共有する場合があります。個人情報・限定公開リンク・認証トークンを含むURLは投稿しないでください。検知の正確性・網羅性は保証されません。危険な可能性のあるリンクは管理者確認や削除の対象になる場合があります。Advisory provided by Google: https://developers.google.com/safe-browsing/v4/advisory

## Separate operator-only canonical bridge (not deployed)

The legacy configuration above is unchanged. The new canonical path is disabled by default, uses separate settings and credentials (reuse of configured legacy host or token is rejected; a distinct DNS alias must still be verified against the actual infrastructure), and cannot be enabled alongside the legacy bridge in the same process. It must not be used to reroute or backfill the legacy Gateway. Existing deployments continue to use their existing configuration; no deployment or registration is automatic.

Before any isolated staging evaluation, verify the separate ingress and D1 target with the catalog maintainers, the actual permitted operator identities and channel IDs, the purpose and sharing notice, and the dedicated bearer. `CANONICAL_SHARE_ENABLED=true`, `ACK_OPERATOR_ONLY_SHARING=true`, `CANONICAL_SHARE_URL`, `CANONICAL_SHARE_TOKEN`, `CANONICAL_SHARE_CHANNEL_IDS`, and `CANONICAL_SHARE_OPERATOR_IDS` are required. Both allowlists must be explicit, non-empty, valid Discord IDs; the channel allowlist must be a subset of monitored channels, excluding the log channel. Keep IDs and secrets out of Git. The operator IDs are checked locally against each new human message; they are not transmitted, and membership or a role alone does not authorize forwarding.

Only one distinct explicit HTTPS URL per message is eligible, rejecting ambiguous adjacent or nested URLs. URL syntax checks do not prove that a page is public or free of personal data; operators must verify this before posting, and the receiver must enforce its official-source allowlist. Multi-URL messages, edits, bots, system/webhook messages and history are excluded. The request still contains exactly `{guild_id, channel_id, url}`, no operator identity/body/role or message ID. Receiver-side source validation and deduplication remain authoritative: repeated delivery may return a successful duplicate receipt, not create another URL record or authorize publication. No automatic retry or persisted message-ID cache is added. A receipt is not a publication grant. The canonical endpoint must independently enforce its operator-only acknowledgement, source rules, and normal public approval/grant gates. Do not enable canonical forwarding in production until that separate staging contract is verified and approved.

### Isolated mention-only sender (no moderation)

For a separately approved test app/channel, `CANONICAL_SHARE_ONLY=true` explicitly selects a different runtime of the same executable. It additionally requires `CANONICAL_SHARE_ENABLED=true`, `CANONICAL_SHARE_BOT_ID` (the dedicated app's bot user ID), `CANONICAL_SHARE_DISCORD_TOKEN` for that app, `CANONICAL_SHARE_GUILD_ID` for the explicitly approved test guild, and the canonical ingress token, URL, exact channel/operator allowlists and acknowledgement above. A mismatch with the authenticated bot's Ready identity fails closed. Legacy bridge and moderation enforcement cannot be enabled in this mode. Generic `DISCORD_TOKEN`/`DISCORD_GUILD_ID`, Google API keys, moderation log channels and generic monitored-channel settings are not used; no automatic fallback or reconnect after disconnect; no moderation, Safe Browsing calls, message updates, history, command registration, or message sends occur.

The dedicated bot must be limited by Discord channel permissions to the approved test channel, with only View Channel needed for receiving new messages; do not grant Administrator, Send Messages, Manage Messages or Read Message History. The sender requests only the standard GUILD_MESSAGES intent, not privileged MESSAGE_CONTENT, members, presence or DMs. [Discord's Gateway documentation](https://docs.discord.com/developers/events/gateway) explains that content is available on messages explicitly mentioning the app. The operator must deliberately mention that bot and include one supported HTTPS URL (`@test-bot https://events.example.net/example`); messages with no exact bot mention, non-operators, other channels, bots/webhooks/system messages, or ambiguous URLs are ignored. The exact literal mention and Discord-parsed mention must both match. The mention and actor ID are never sent to the ingress. No authorization is inferred merely from bot presence or the channel name.

This is a code-only, disabled-by-default mode. Startup has a 30-second cancellable watchdog (a blocked Discord handshake exits the process without waiting on its mutex); no messages are accepted or sent before startup and Ready both succeed. Shutdown has a bounded close watchdog. Use only a short-lived isolated host with **no automatic restart**; the existing Fly always-on/restart example below is for the full moderation bot and must not be used for an isolated share-only test. Verify the separate bot application/identity, channel permissions, notice and authorized operator before a bounded synthetic test; use separate credentials kept in the authorized secret store. Do not deploy this mode over the existing moderation bot or Gateway, install apps, enable privileged intents, or collect actual member messages as part of a synthetic test. Stop the isolated process and disable its isolated ingress after verification.

## Always-on hosting with Fly.io

The bot keeps an outbound Discord Gateway connection and does not serve HTTP. `fly.toml.example` starts one always-on Machine in Tokyo, configures no public service, and asks Fly to restart the process after exits. Copy it to `fly.toml`, confirm the app name is available, create the app, then configure its required secrets and IDs before the first deploy; otherwise the bot exits on startup. Fly's current published example for a 256 MB shared CPU Machine is USD $2.19 per 30 days in its lowest-priced regions, before outbound traffic; NRT pricing is region-specific and may be higher. The example starts with enforcement and community sharing disabled.

This deploys the full existing Link Guard, not a share-only process. All `DISCORD_CHANNEL_IDS` are still checked with Google Safe Browsing and the in-memory spam detector; automatic deletion stays off in this template, though configured spam alerts may be sent to the log channel.

Store `DISCORD_TOKEN` and `GOOGLE_API_KEY` as Fly secrets. Add the required guild/channel/log IDs there too. The existing bot refuses to start unless `ACK_URL_SHARING=true`, so publish the existing Safe Browsing notice before setting it. Keep `COMMUNITY_SHARE_ENABLED=false` until the community ingress, target channel IDs, source rules and member notice are ready. Never put credentials in `fly.toml` or Git.

`Dockerfile` builds a static Linux binary and runs it as a non-root user. No public service or port is configured, and the bot needs no persistent volume.

## Verification

- `go test ./...`, `go vet ./...`, `go build ./cmd/linkguard`, and GitHub Actions `go test -race ./...` passed.
- Live Discord Gateway integration and live Google API requests remain unverified.
- Before production: integration tests, URL fuzz tests, dependency security review, load tests, privacy-preserving threat lookup and alert aggregation.

## References

- https://developers.google.com/safe-browsing/reference/rest/v5/urls/search
- https://developers.google.com/safe-browsing/reference/Appropriate.Usage
- https://developers.google.com/safe-browsing/terms
- https://discord.com/developers/docs/intro

## License

MIT
