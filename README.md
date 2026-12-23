# Event Link Guard

A lightweight Discord security bot written in Go for event-sharing communities. Focused on malicious URLs and message spam.

**Experimental MVP. The Cloudflare runtime is monitor-only by default and has not been validated against a live Discord server or Google API.**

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

Channel IDs can be comma separated. Optional SPAM_CHANNEL_IDS defaults to DISCORD_CHANNEL_IDS. The log channel must not be monitored. The Go command does not load `.env` automatically. Never commit credentials. The Go command requires a continuously running host; the Cloudflare deployment is in `cloudflare/`.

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

## Cloudflare Workers + Durable Objects

The deployment target is `cloudflare/`. A scheduled Worker starts one Durable Object, which maintains the Discord Gateway connection, processes new messages and edits, and reconnects or resumes after disconnections. The Worker has no public route. The Cloudflare implementation preserves URL inspection, spam detection, optional moderation actions, and the opt-in community event bridge.

Durable Object outbound WebSockets cannot hibernate. A recurring timer keeps the Gateway client active, so the account's Durable Object duration allowance is used continuously. The estimated one-instance usage is close to the Free plan's daily allowance; review Cloudflare usage and configure a spending limit if using a Paid account. See [Cloudflare Durable Objects pricing](https://developers.cloudflare.com/durable-objects/platform/pricing/) and the [deployment instructions](cloudflare/README.md).

Deletion and community sharing are disabled by default. Before deployment, configure the bot token, Google Safe Browsing key, server and channel IDs, and acknowledge the published member notice. For community sharing, separately configure the ingress URL and token and publish its notice. Do not commit credentials. The Cloudflare deployment has not yet been configured or validated against a live Discord server.

## Verification

- GitHub Actions runs the existing Go checks and TypeScript typechecking for the Cloudflare Worker.
- Live Discord Gateway integration and live Google API requests remain unverified.
- Before production: integration tests, URL fuzz tests, dependency security review, load tests, privacy-preserving threat lookup and alert aggregation.

## References

- https://developers.google.com/safe-browsing/reference/rest/v5/urls/search
- https://developers.google.com/safe-browsing/reference/Appropriate.Usage
- https://developers.google.com/safe-browsing/terms
- https://discord.com/developers/docs/intro

## License

MIT
