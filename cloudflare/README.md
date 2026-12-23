# Cloudflare Workers + Durable Objects

This is the Cloudflare runtime for Event Link Guard. One named Durable Object holds one outbound Discord Gateway connection. A five-minute Cron Trigger starts or repairs the connection after a deploy or runtime restart. The Durable Object also schedules its own watchdog and handles Discord Gateway heartbeats, reconnects, and session resume.

## Configure

1. Enable the bot's privileged **Message Content Intent** in the Discord Developer Portal.
2. Give the bot View Channel and Read Message History in every monitored channel. Add Manage Messages only if deletion is deliberately enabled. Give it View Channel and Send Messages in the private log channel.
3. Publish the Safe Browsing notice to members before acknowledging URL inspection. The bot sends eligible full public URLs to Google Safe Browsing.
4. Install Node.js supported by Wrangler and Docker is not required.

From this directory, install dependencies:

```sh
npm install
```

Set required Cloudflare Worker secrets without putting values in Git or chat:

```sh
npx wrangler secret put DISCORD_TOKEN
npx wrangler secret put GOOGLE_API_KEY
npx wrangler secret put DISCORD_GUILD_ID
npx wrangler secret put DISCORD_CHANNEL_IDS
npx wrangler secret put DISCORD_LOG_CHANNEL_ID
npx wrangler secret put ACK_URL_SHARING
```

Set `ACK_URL_SHARING` to `true` only after publishing the notice. IDs are comma-separated where multiple channels are accepted. `SPAM_CHANNEL_IDS` is optional and defaults to `DISCORD_CHANNEL_IDS`:

```sh
npx wrangler secret put SPAM_CHANNEL_IDS
```

The defaults in `wrangler.jsonc` are monitor-only: `ENFORCE=false`, `SPAM_ENFORCE=false`, and `COMMUNITY_SHARE_ENABLED=false`.

To enable the opt-in community event bridge, first publish its separate member notice and configure the ingress allowlist. Then set these secrets and change `COMMUNITY_SHARE_ENABLED` to `true` in `wrangler.jsonc`:

```sh
npx wrangler secret put ACK_COMMUNITY_SHARING
npx wrangler secret put COMMUNITY_SHARE_URL
npx wrangler secret put COMMUNITY_SHARE_TOKEN
npx wrangler secret put COMMUNITY_SHARE_CHANNEL_IDS
```

The community endpoint must be the exact HTTPS `/share` URL. The token must be 43–128 URL-safe characters. Share channels must be among the monitored channels. Only new default messages from non-bots and non-webhooks are considered. A message with more than five explicit URLs is skipped. Only public HTTPS URLs pass the privacy filter. The ingress receives `{ guild_id, channel_id, url }`; message text, author, message ID, and attachments are not sent. It creates an unpublished candidate for operator review; it does not publish an event automatically.

## Deploy

```sh
npm run typecheck
npm run deploy
```

The Cron Trigger can take several minutes to propagate. After it starts, check `npx wrangler tail` for generic lifecycle messages. Do not paste tokens or API keys into the terminal command line, Git, or chat. No bot is active until all required secrets and IDs are set. Keep deletion switches off during the first live observation period.

## Runtime and recovery

The Durable Object uses the outbound Discord WebSocket client API, which cannot hibernate. A periodic timer keeps the object available for the Gateway; this intentionally consumes Durable Object duration. The account's free allowance is close to the expected duration of one always-on instance, so watch the Cloudflare usage chart and consider an account spending limit. Worker and host restarts still happen; the Gateway session is checkpointed and resumed when possible, with reconnect fallback.

URL checks use the Gateway message snapshot, so routine messages do not need a Discord REST read. The bot fetches the current message only when Safe Browsing reports a threat, to avoid acting on content that has since changed. Up to four URL messages and four Safe Browsing requests are processed at once. Duplicate URL checks share one in-flight request; the bounded in-memory verdict cache holds up to 4,096 entries.

The Worker has no public route and accepts no inbound control requests. The scheduled handler is the only entry point that starts the singleton Bot object. Cloudflare dashboard analytics and runtime logs are not configured to record message content or posted URLs.

## Known limitations

- Message Content Intent must be approved/enabled for the Discord application.
- Cloudflare runtime changes can disconnect the Gateway; reconnection and resume are best-effort and delivery gaps remain possible.
- Message queues and spam history are bounded and in memory. Restarting can drop queued work and reset spam windows.
- This code has not been validated against the live Discord server or live Google Safe Browsing credentials.

