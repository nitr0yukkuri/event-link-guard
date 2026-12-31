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

## Optional community event sharing bridge

The bridge is disabled by default. When explicitly enabled, the bridge considers only new messages posted intentionally by an explicitly allowlisted operator in `COMMUNITY_SHARE_CHANNEL_IDS`, which must also be in `DISCORD_CHANNEL_IDS`. Use a dedicated, consented event-submission channel: general member posts are not collected into the LP, even if they contain an eligible URL or role mention. The existing URL and spam moderation is separate and retains its own configured scope. The bridge skips bots, webhooks and system messages. It sends at most five explicit HTTPS URLs per message; a message with more than five URLs is skipped. By default, each request contains only `{guild_id, channel_id, url}` and goes to the configured HTTPS community ingress. A separately opted-in classification hint extension is described below. The bridge does not send the message body, author, message ID or attachments. It does not backfill history or process edits. The ingress applies its own exact guild/channel and official-source allowlists, deduplicates URLs and creates an unpublished review candidate. A moderator must review and approve each event.

The URL queue remains in memory and bounded to 128 items. Each job expires two minutes after enqueue; delivery is limited to three HTTP attempts and 80 seconds, with exponential backoff, additive jitter and Retry-After-aware cooldown on transient errors. The single delivery worker does not start another request during an active ingress cooldown. A long wait beyond the job deadline, queue overflow or restart can still lose a share. Re-submit manually if needed; there is no disk spool or automatic history backfill.

Before each send, including retries, the bot re-reads only the originally submitted operator message in its allowed channel. The URL, allowed operator, and canonical hints must still match. A private, time-limited queue envelope carries only the Discord message ID for that check, in addition to the URL share job; it is never persisted, logged or included in the outbound payload. The bot does not transmit the reread message, message ID, author ID, raw role IDs or attachments. If it has been withdrawn, changed, is no longer authorized, or cannot be re-read, the send is abandoned. Deletion after acceptance still requires the LP operator to handle withdrawal. No new intents or channels are needed; confirm the existing read-message permission in staging. Update the notice before enabling this behavior.

`community_share_delivery` emits aggregate counters and queue depth once per minute and at normal shutdown: queued, accepted, rejected, expired, overflow, retry attempts, abandoned deliveries and changed/unavailable source checks. Counters reset at process restart and are not event-level receipts or proof of publication. They include no identifiers or URL. Investigate a rising backlog or dropped count before increasing limits.

The current community ingress stores a canonical URL record for deduplication and publication checks. It has a 10,000-record capacity limit and no automatic expiry; deleting or editing the Discord post does not delete that record. An operator must remove it from the community service when requested. This bridge does not configure or perform retention cleanup.

Before enabling, confirm the selected channels, source rules and member notice. The additional notice and consent have not been obtained by this implementation; keep production sharing disabled until the operator documents them. Configure `COMMUNITY_SHARE_OPERATOR_IDS` as a nonempty comma-separated list of explicitly approved Discord user IDs (not role IDs; no wildcard / implicit all-users option). Missing, invalid, duplicated or oversized operator configuration disables the URL bridge and role hints, without interrupting existing security moderation. Actual author IDs are compared at runtime only; they are not copied into queue jobs, payloads, or new logs. Restrict submissions to operators and public official individual event URLs; receiver checks still apply. After the above checks, set `COMMUNITY_SHARE_ENABLED=true` and `ACK_COMMUNITY_SHARING=true`, provide `COMMUNITY_SHARE_URL` as the exact HTTPS `/share` endpoint, store the 43–128 character URL-safe bearer token in the bot host's secret store, and set the allowed channel IDs. Keep the token out of Git and chat. `ACK_COMMUNITY_SHARING=true` is a deliberate startup gate; no notice is assumed from a channel name alone.

Suggested notice:

> このチャンネルでは、運営者が意図して共有する新着の公開HTTPSイベントURLのみを、イベント候補の確認用として運営用サービスへ送ります。一般参加者の投稿を本サービスへの掲載候補として自動収集することはありません。別途案内のあるURL安全確認・連投対策とは異なる機能です。受信側は公式ホストの個別イベントページと確認できたURLだけを候補化します。投稿本文・投稿者・メッセージIDはそのサービスへ送りません。送信前には元の運営者投稿を再取得して変更・撤回を確認します。そのためのメッセージIDは短時間のメモリ内確認に限定し、保存・ログ・運営サービスへの送信をしません。受信側は正規化したURLを重複判定と掲載確認のために保存し、現在は自動期限がありません。Discord上の投稿を削除してもURL記録は消えず、運営者への連絡で削除します。候補は運営者が公式情報を確認してから掲載します。個人情報、認証付きURL、限定公開リンクは投稿しないでください。訂正・撤回は運営者へ連絡してください。

Deletion/correction request handling: the LP operator should identify the affected event by its public URL, stop its publication promptly if appropriate, remove the corresponding retained shared URL and any private candidate/hints using the LP service's operator procedures, and confirm the outcome to the requester. Discord message deletion alone does not erase the stored URL. Do not ask requesters to supply their Discord IDs to the catalog. This bot does not provide automatic retention cleanup or deletion; its existing security moderation handling remains separate.

### Optional role mention classification hints

The bridge can include an optional `hints` array of canonical facet suggestions derived from role mentions in a *new* allowed operator event-share message. The values are intended to help editorial review: a mention is neither official event evidence nor permission to publish. The LP ingress must support the extension **before** the bot is enabled; a receiver that accepts only the three legacy fields may reject a hinted request.

- Enable the normal bridge and its acknowledgement first. Separately set `COMMUNITY_SHARE_ROLE_HINTS_ENABLED=true`, `ACK_COMMUNITY_ROLE_HINTS=true` after publishing the additional member notice below, and `COMMUNITY_SHARE_ROLE_HINTS` to a JSON object mapping explicitly reviewed Discord role IDs to canonical hints. Disabled by default; when disabled, the operator-only bridge uses the legacy three-field payload. An invalid operator allowlist disables the bridge and hints together. When the bridge is off, stale hint settings are ignored. If the bridge is active but hint acknowledgement or configuration is missing or invalid, the bot logs a generic warning and continues operator-only URL sharing without hints; existing security moderation remains active.
- Store the mapping in deployment configuration or a secret. Never use example IDs in production. Unknown Discord role mentions are ignored; raw role IDs, author/member roles, message body, message ID and attachments are not added to the share job or sent to the ingress. The bot uses Discord's actual mention role IDs, not role-name guesses, member profiling or a string search of the message. It does not request additional Gateway intents, grant roles, or generate pings.
- Every hint must be one of these 19 stable values:

| Facet | Allowed canonical values |
| --- | --- |
| Category | `category:conference`, `category:hackathon`, `category:meetup` |
| Student support | `support:yes` |
| Topic | `topic:frontend`, `topic:backend`, `topic:infrastructure`, `topic:mobile`, `topic:security` |
| Region | `region:kansai`, `region:kanto`, `region:tokai`, `region:kyushu`, `region:hokkaido`, `region:tohoku`, `region:hokuriku_koshinetsu`, `region:chugoku_shikoku`, `region:overseas` |
| Format | `format:online` |

For example, in a dedicated test server with synthetic IDs:

```json
{
  "123456789012345670": "topic:infrastructure",
  "123456789012345671": "region:kansai",
  "123456789012345672": "support:yes"
}
```

For a matching one-link message, the outbound body is:

```json
{
  "guild_id": "12345678901234567",
  "channel_id": "23456789012345678",
  "url": "https://events.example.org/123",
  "hints": ["region:kansai", "topic:infrastructure"]
}
```

The hint array is sorted, deduplicated, and limited to 19 values; the key is omitted entirely when no matching hint exists. If more than one distinct explicit HTTP(S) URL appears, no hints are attached to any URL, even if some URLs are later rejected by the existing safety filter. Invalid configuration (including duplicate IDs, unknown facets, malformed or oversized JSON) is rejected without printing its contents. No history, edits, bot/system/webhook messages, or unauthorized channels are added to the collection scope.

Additional member notice for this opt-in (Japanese):

> イベント共有の許諾済みチャンネルでは、運営者が明示共有した新着の公開イベントURLと同じ投稿に含まれる、運営者が設定した興味・地域・形式等のロールメンションから、粗い分類候補（例：関西・インフラ）を作り、確認用としてURLと一緒に運営サービスへ送る場合があります。ロールID・投稿者・投稿本文・メッセージID・個人の保有ロールはこの連携へ送信しません。送信前の同意範囲・削除・変更の再確認に限り、元の運営者投稿をBotが短時間メモリ内で識別し、同じチャンネルから再取得します。メッセージIDは永続保存・ログ記録しません。複数URLの投稿には分類候補を付けません。分類候補は公式情報の確認や公開承認とは別です。訂正・撤回は運営者へご連絡ください。

Rollout: deploy the compatible ingress first in an isolated staging environment, confirm the notice, channel allowlist, operator user-ID allowlist and role-ID mapping, then enable both new gates on the bot. Test a single synthetic URL, a message without role mentions, and ambiguous multiple URLs. Hints should remain review-only and unpublished. Setting `COMMUNITY_SHARE_ROLE_HINTS_ENABLED=false` restores the existing v1 payload without touching the URL-sharing bridge or moderation. No production rollout or real Discord permission change is part of this implementation.

Example member notice (Japanese):

> 公開イベント共有チャンネルでは、フィッシング等の対策として投稿された公開URLをGoogle Safe Browsingに照会する場合があります。Googleは送信情報を利用し、第三者と共有する場合があります。個人情報・限定公開リンク・認証トークンを含むURLは投稿しないでください。検知の正確性・網羅性は保証されません。危険な可能性のあるリンクは管理者確認や削除の対象になる場合があります。Advisory provided by Google: https://developers.google.com/safe-browsing/v4/advisory

## Always-on hosting with Fly.io

The bot keeps an outbound Discord Gateway connection and does not serve HTTP. `fly.toml.example` starts one always-on Machine in Tokyo, configures no public service, and asks Fly to restart the process after exits. Copy it to `fly.toml`, confirm the app name is available, create the app, then configure its required secrets and IDs before the first deploy; otherwise the bot exits on startup. Fly's current published example for a 256 MB shared CPU Machine is USD $2.19 per 30 days in its lowest-priced regions, before outbound traffic; NRT pricing is region-specific and may be higher. The example starts with enforcement and community sharing disabled.

This deploys the full existing Link Guard, not a share-only process. All `DISCORD_CHANNEL_IDS` are still checked with Google Safe Browsing and the in-memory spam detector; automatic deletion stays off in this template, though configured spam alerts may be sent to the log channel.

Store `DISCORD_TOKEN` and `GOOGLE_API_KEY` as Fly secrets. Add the required guild/channel/log IDs there too. The existing bot refuses to start unless `ACK_URL_SHARING=true`, so publish the existing Safe Browsing notice before setting it. Keep `COMMUNITY_SHARE_ENABLED=false` until the community ingress, target channel/operator user IDs, source rules and member notice and consent are ready. Never put credentials in `fly.toml` or Git.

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
