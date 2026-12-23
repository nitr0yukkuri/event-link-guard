import { DurableObject } from "cloudflare:workers";
import { loadConfig, type Config, type Env } from "./config";
import { extractURLs, GoogleSafeBrowsing, publicURL } from "./guard";
import { readTextLimited } from "./http";
import { SpamDetector, type SpamResult } from "./spam";

interface GatewayPacket {
	op: number;
	d?: unknown;
	s?: number | null;
	t?: string;
}
interface DiscordAuthor {
	id?: string;
	bot?: boolean;
	system?: boolean;
}
interface DiscordMessage {
	id?: string;
	guild_id?: string;
	channel_id?: string;
	content?: string;
	author?: DiscordAuthor;
	webhook_id?: string;
	type?: number;
}
interface GatewayHello {
	heartbeat_interval?: number;
}

const GATEWAY_API_VERSION = "10";
const INTENTS_GUILD_MESSAGES = 1 << 9;
const INTENTS_MESSAGE_CONTENT = 1 << 15;
const HEARTBEAT_ACK_DEADLINE_FACTOR = 1.5;
const GATEWAY_HELLO_TIMEOUT_MS = 30_000;
const KEEPALIVE_MS = 10 * 60_000;

function sleep(ms: number): Promise<void> {
	return new Promise((resolve) => setTimeout(resolve, ms));
}

function gatewayConnectURL(base: string): string {
	const url = new URL(base);
	if (url.protocol !== "wss:") throw new Error("invalid Discord Gateway URL");
	url.searchParams.set("v", GATEWAY_API_VERSION);
	url.searchParams.set("encoding", "json");
	return url.toString();
}

export class BotRuntime extends DurableObject<Env> {
	private socket?: WebSocket;
	private config?: Config;
	private safeBrowsing?: GoogleSafeBrowsing;
	private readonly spam = new SpamDetector();
	private sequence: number | null = null;
	private sessionId = "";
	private resumeURL = "";
	private heartbeatInterval = 0;
	private heartbeatPending = false;
	private heartbeatTimer?: ReturnType<typeof setInterval>;
	private heartbeatTimeout?: ReturnType<typeof setTimeout>;
	private connectionTimeout?: ReturnType<typeof setTimeout>;
	private keepaliveTimer?: ReturnType<typeof setInterval>;
	private reconnectAttempts = 0;
	private reconnectDelay?: number;
	private connecting = false;
	private urlPending = 0;
	private urlDrainScheduled = false;
	private readonly urlQueue: DiscordMessage[] = [];
	private spamPending = 0;
	private sharePending = 0;
	private spamChain: Promise<void> = Promise.resolve();
	private shareChain: Promise<void> = Promise.resolve();

	constructor(ctx: DurableObjectState, env: Env) {
		super(ctx, env);
	}

	async start(): Promise<boolean> {
		try {
			this.config ??= loadConfig(this.env);
			this.safeBrowsing ??= new GoogleSafeBrowsing(this.config.googleApiKey);
		} catch {
			console.error("bot configuration is invalid; gateway is not started");
			return false;
		}

		if (!this.keepaliveTimer) {
			this.keepaliveTimer = setInterval(() => {
				this.ctx.waitUntil(this.ensureConnected());
			}, KEEPALIVE_MS);
		}
		await this.ensureConnected();
		return true;
	}

	async alarm(): Promise<void> {
		await this.start();
	}

	private async ensureConnected(): Promise<void> {
		if (this.connecting || (this.socket && (this.socket.readyState === WebSocket.OPEN || this.socket.readyState === WebSocket.CONNECTING))) return;
		this.connecting = true;
		try {
			this.sequence = await this.ctx.storage.get<number>("gateway:sequence") ?? null;
			this.sessionId = await this.ctx.storage.get<string>("gateway:session") ?? "";
			this.resumeURL = await this.ctx.storage.get<string>("gateway:resume_url") ?? "";
			const base = this.sessionId && this.resumeURL ? this.resumeURL : await this.getInitialGatewayURL();
			const endpoint = gatewayConnectURL(base);
			const socket = new WebSocket(endpoint);
			this.socket = socket;
			this.connectionTimeout = setTimeout(() => {
				if (socket === this.socket) {
					try { socket.close(4000, "discord gateway hello timed out"); } catch { /* already closed */ }
				}
			}, GATEWAY_HELLO_TIMEOUT_MS);
			socket.addEventListener("message", (event) => {
				this.ctx.waitUntil(this.handleGatewayMessage(socket, event.data).catch(() => {
					console.warn("discord gateway packet could not be processed");
				}));
			});
			socket.addEventListener("close", (event) => {
				this.onSocketClose(socket, event.code);
			});
			socket.addEventListener("error", () => {
				try { socket.close(4000, "gateway transport error"); } catch { /* already closed */ }
			});
		} catch {
			this.socket = undefined;
			this.scheduleReconnect(5_000);
		} finally {
			this.connecting = false;
		}
	}

	private async getInitialGatewayURL(): Promise<string> {
		const stored = await this.ctx.storage.get<string>("gateway:initial_url");
		if (stored) return stored;
		const response = await this.discordRequest("/gateway/bot");
		if (!response.ok) throw new Error("Discord Gateway URL request failed");
		const data = await response.json() as { url?: string };
		if (!data.url) throw new Error("Discord Gateway URL is missing");
		await this.ctx.storage.put("gateway:initial_url", data.url);
		return data.url;
	}

	private async handleGatewayMessage(socket: WebSocket, raw: string | ArrayBuffer | Blob): Promise<void> {
		if (socket !== this.socket) return;
		let packet: GatewayPacket;
		try {
			const text = typeof raw === "string" ? raw : raw instanceof ArrayBuffer ? new TextDecoder().decode(raw) : await raw.text();
			packet = JSON.parse(text) as GatewayPacket;
		} catch {
			console.warn("discord gateway sent an unreadable packet");
			return;
		}
		if (typeof packet.s === "number") {
			this.sequence = packet.s;
			this.ctx.waitUntil(this.ctx.storage.put("gateway:sequence", packet.s));
		}
		switch (packet.op) {
			case 10: {
				const hello = packet.d as GatewayHello;
				if (!hello || !Number.isFinite(hello.heartbeat_interval) || (hello.heartbeat_interval ?? 0) < 1_000) {
					socket.close(4000, "invalid gateway hello");
					return;
				}
				if (this.connectionTimeout) clearTimeout(this.connectionTimeout);
				this.connectionTimeout = undefined;
				this.startHeartbeats(socket, hello.heartbeat_interval!);
				if (this.sessionId && this.sequence !== null && this.resumeURL) {
					this.send(socket, { op: 6, d: { token: this.env.DISCORD_TOKEN, session_id: this.sessionId, seq: this.sequence } });
				} else {
					this.send(socket, {
						op: 2,
						d: {
							token: this.env.DISCORD_TOKEN,
							intents: INTENTS_GUILD_MESSAGES | INTENTS_MESSAGE_CONTENT,
							properties: { os: "linux", browser: "event-link-guard", device: "event-link-guard" },
							large_threshold: 50,
						},
					});
				}
				return;
			}
			case 1:
				this.heartbeat(socket, true);
				return;
			case 7:
				this.reconnectDelay = 1_000 + Math.floor(Math.random() * 2_000);
				try { socket.close(4000, "discord requested reconnect"); } catch { /* already closed */ }
				return;
			case 9: {
				const canResume = packet.d === true;
				if (!canResume) await this.clearSession();
				this.reconnectDelay = 1_000 + Math.floor(Math.random() * 4_000);
				try { socket.close(4000, "discord invalidated session"); } catch { /* already closed */ }
				return;
			}
			case 11:
				if (this.heartbeatTimeout) clearTimeout(this.heartbeatTimeout);
				this.heartbeatTimeout = undefined;
				this.heartbeatPending = false;
				return;
			case 0:
				await this.handleDispatch(packet);
				return;
			default:
				return;
		}
	}

	private startHeartbeats(socket: WebSocket, interval: number): void {
		if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
		if (this.heartbeatTimeout) clearTimeout(this.heartbeatTimeout);
		this.heartbeatPending = false;
		this.heartbeatInterval = interval;
		const jitter = Math.floor(Math.random() * interval);
		setTimeout(() => {
			if (socket !== this.socket) return;
			this.heartbeat(socket);
			this.heartbeatTimer = setInterval(() => this.heartbeat(socket), interval);
		}, jitter);
	}

	private heartbeat(socket: WebSocket, requested = false): void {
		if (socket !== this.socket || socket.readyState !== WebSocket.OPEN) return;
		if (this.heartbeatPending) {
			if (requested) {
				this.send(socket, { op: 1, d: this.sequence });
				return;
			}
			try { socket.close(4000, "discord heartbeat acknowledgement missed"); } catch { /* already closed */ }
			return;
		}
		this.heartbeatPending = true;
		this.send(socket, { op: 1, d: this.sequence });
		this.heartbeatTimeout = setTimeout(() => {
			if (socket === this.socket && this.heartbeatPending) {
				try { socket.close(4000, "discord heartbeat acknowledgement timed out"); } catch { /* already closed */ }
			}
		}, Math.ceil(this.heartbeatInterval * HEARTBEAT_ACK_DEADLINE_FACTOR));
	}

	private send(socket: WebSocket, value: unknown): void {
		if (socket.readyState !== WebSocket.OPEN) return;
		try { socket.send(JSON.stringify(value)); } catch {
			try { socket.close(4000, "discord gateway send failed"); } catch { /* already closed */ }
		}
	}

	private async handleDispatch(packet: GatewayPacket): Promise<void> {
		const data = packet.d as Record<string, unknown> | undefined;
		if (!data) return;
		if (packet.t === "READY") {
			this.sessionId = typeof data.session_id === "string" ? data.session_id : "";
			this.resumeURL = typeof data.resume_gateway_url === "string" ? data.resume_gateway_url : "";
			await this.ctx.storage.put({
				"gateway:session": this.sessionId,
				"gateway:resume_url": this.resumeURL,
			});
			this.reconnectAttempts = 0;
			console.log("discord gateway ready");
			return;
		}
		if (packet.t === "RESUMED") {
			this.reconnectAttempts = 0;
			console.log("discord gateway session resumed");
			return;
		}
		if (packet.t === "MESSAGE_CREATE") {
			const message = data as unknown as DiscordMessage;
			this.ctx.waitUntil(this.handleCreate(message));
		} else if (packet.t === "MESSAGE_UPDATE") {
			const message = data as unknown as DiscordMessage;
			this.enqueueURLCheck(message);
		}
	}

	private onSocketClose(socket: WebSocket, code: number): void {
		if (socket !== this.socket) return;
		this.socket = undefined;
		if (this.connectionTimeout) clearTimeout(this.connectionTimeout);
		if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
		if (this.heartbeatTimeout) clearTimeout(this.heartbeatTimeout);
		this.heartbeatTimer = undefined;
		this.heartbeatTimeout = undefined;
		this.connectionTimeout = undefined;
		this.heartbeatPending = false;
		const delay = this.reconnectDelay ?? Math.min(60_000, 1_000 * 2 ** Math.min(this.reconnectAttempts++, 6)) + Math.floor(Math.random() * 1_000);
		this.reconnectDelay = undefined;
		if (code === 4004 || code === 4014) console.error("discord rejected bot authentication or privileged intents");
		const needsFreshSession = code === 4003 || code === 4007 || code === 4009;
		if (needsFreshSession) console.warn("discord gateway session is invalid; starting a new session");
		this.scheduleReconnect(delay, needsFreshSession);
	}

	private scheduleReconnect(delay: number, clearSession = false): void {
		this.ctx.waitUntil((async () => {
			if (clearSession) await this.clearSession();
			const next = Date.now() + delay;
			const current = await this.ctx.storage.getAlarm();
			if (current === null || next < current) await this.ctx.storage.setAlarm(next);
		})());
	}

	private async clearSession(): Promise<void> {
		this.sessionId = "";
		this.resumeURL = "";
		this.sequence = null;
		await this.ctx.storage.delete(["gateway:session", "gateway:resume_url", "gateway:sequence"]);
	}

	private async handleCreate(message: DiscordMessage): Promise<void> {
		const config = this.config;
		if (!config || !message.id || !message.channel_id || message.guild_id !== config.guildId || !config.channels.has(message.channel_id)) return;
		if (message.author?.id && config.spamChannels.has(message.channel_id) && !message.author.bot && !message.webhook_id) {
			this.enqueueSpam(message);
		}
		if (config.communityShareEnabled && message.type === 0) this.enqueueCommunityShare(message);
		this.enqueueURLCheck(message);
	}

	private enqueueSpam(message: DiscordMessage): void {
		if (this.spamPending >= 128) {
			console.warn("spam queue is full");
			return;
		}
		this.spamPending++;
		this.spamChain = this.spamChain.then(async () => {
			const config = this.config;
			if (!config || !message.author?.id || !message.id || !message.channel_id) return;
			const result = await this.spam.observe(message.author.id, message.id, message.content ?? "");
			if (result.capacityExceeded) {
				console.warn("spam detector capacity exceeded");
				return;
			}
			if (result.reason && (result.alert || config.spamEnforce)) await this.processSpam(message, result, config);
		}).catch(() => {
			console.warn("spam detection failed");
		}).finally(() => {
			this.spamPending--;
		});
		this.ctx.waitUntil(this.spamChain);
	}

	private async processSpam(message: DiscordMessage, result: SpamResult, config: Config): Promise<void> {
		if (!result.reason || !message.id || !message.channel_id || !message.author?.id) return;
		let action = "retained";
		if (config.spamEnforce) action = await this.deleteMessage(message.channel_id, message.id) ? "deleted" : "delete_failed";
		if (!result.alert) return;
		const text = `連投検知: ${result.reason} / ${action}\nuser: \`${message.author.id}\` channel: \`${message.channel_id}\` message: \`${message.id}\`\ncount: ${result.count}（同一ユーザーの通知は30秒間抑制）`;
		await this.sendLog(config.logChannel, text);
	}

	private enqueueCommunityShare(message: DiscordMessage): void {
		const config = this.config;
		if (
			!config?.communityShareEnabled ||
			!message.channel_id ||
			!config.shareChannels.has(message.channel_id) ||
			!message.author ||
			message.author.bot ||
			message.author.system ||
			message.webhook_id
		) return;
		const urls = extractURLs(message.content ?? "");
		if (!urls.length || urls.length > 5) return;
		for (const raw of urls) {
			if (!publicURL(raw)) continue;
			try {
				if (new URL(raw).protocol !== "https:") continue;
			} catch { continue; }
			if (this.sharePending >= 128) {
				console.warn("community share queue is full");
				return;
			}
			this.sharePending++;
			this.shareChain = this.shareChain.then(() => this.sendCommunityShare(config, message.channel_id!, raw)).catch(() => {
				console.warn("community share submission failed");
			}).finally(() => {
				this.sharePending--;
			});
			this.ctx.waitUntil(this.shareChain);
		}
	}

	private async sendCommunityShare(config: Config, channelId: string, raw: string): Promise<void> {
		try {
			const response = await fetch(config.shareUrl, {
				method: "POST",
				redirect: "manual",
				signal: AbortSignal.timeout(6_000),
				headers: {
					Authorization: `Bearer ${config.shareToken}`,
					"Content-Type": "application/json",
				},
				body: JSON.stringify({ guild_id: config.guildId, channel_id: channelId, url: raw }),
			});
			if (response.status !== 200) throw new Error("ingress rejected request");
			const text = await readTextLimited(response, 1024);
			if (text === undefined || !(JSON.parse(text) as { accepted?: boolean }).accepted) throw new Error("ingress rejected request");
		} catch {
			console.warn("community share submission failed");
		}
	}

	private enqueueURLCheck(message: DiscordMessage): void {
		if (!message.id || !message.channel_id || !message.guild_id || typeof message.content !== "string" || !this.config) return;
		if (message.guild_id !== this.config.guildId || !this.config.channels.has(message.channel_id)) return;
		if (!extractURLs(message.content).length) return;
		if (this.urlPending >= 64) {
			console.warn("URL inspection queue is full");
			return;
		}
		this.urlPending++;
		this.urlQueue.push(message);
		this.drainURLQueue();
	}

	private drainURLQueue(): void {
		if (this.urlDrainScheduled || this.urlQueue.length === 0) return;
		this.urlDrainScheduled = true;
		this.ctx.waitUntil((async () => {
			try {
				while (this.urlQueue.length > 0) {
					const batch = this.urlQueue.splice(0, 4);
					await Promise.all(batch.map(async (message) => {
						try {
							await this.inspectMessage(message);
						} catch {
							console.warn("URL inspection failed");
						} finally {
							this.urlPending--;
						}
					}));
				}
			} finally {
				this.urlDrainScheduled = false;
			}
		})());
	}

	private async inspectMessage(message: DiscordMessage): Promise<void> {
		const config = this.config;
		const checker = this.safeBrowsing;
		const channelId = message.channel_id;
		const messageId = message.id;
		const content = message.content;
		if (!config || !checker || !channelId || !messageId || typeof content !== "string") return;
		if (!message.author || message.author.bot || message.webhook_id) return;

		const inspection = await checker.inspect(content);
		if (inspection.verdict === "NO_MATCH") return;
		let action = "retained";
		if (inspection.verdict === "THREAT_MATCH") {
			const current = await this.getMessage(channelId, messageId);
			if (!current || current.content !== content || !current.author || current.author.bot || current.webhook_id) return;
			if (config.enforce) action = await this.deleteMessage(channelId, messageId) ? "deleted" : "delete_failed";
		}
		let text = `URL検査: ${inspection.verdict} / ${action}\nchannel: \`${channelId}\` message: \`${messageId}\`\nreason: \`${inspection.reason}\``;
		if (inspection.verdict === "THREAT_MATCH") {
			text += "\n危険な可能性があります。検知の正確性は保証されません。 Advisory provided by Google: <https://developers.google.com/safe-browsing/v4/advisory>";
		}
		await this.sendLog(config.logChannel, text);
	}

	private async getMessage(channelId: string, messageId: string): Promise<DiscordMessage | undefined> {
		try {
			const response = await this.discordRequest(`/channels/${channelId}/messages/${messageId}`);
			if (!response.ok) {
				await response.body?.cancel();
				return undefined;
			}
			return await response.json() as DiscordMessage;
		} catch {
			console.warn("discord message fetch failed");
			return undefined;
		}
	}

	private async deleteMessage(channelId: string, messageId: string): Promise<boolean> {
		try {
			const response = await this.discordRequest(`/channels/${channelId}/messages/${messageId}`, { method: "DELETE" });
			return response.status === 204;
		} catch {
			return false;
		}
	}

	private async sendLog(channelId: string, content: string): Promise<void> {
		try {
			const response = await this.discordRequest(`/channels/${channelId}/messages`, {
				method: "POST",
				headers: { "Content-Type": "application/json" },
				body: JSON.stringify({ content, allowed_mentions: { parse: [] } }),
			});
			if (!response.ok) console.warn("discord moderator notification failed");
			await response.body?.cancel();
		} catch {
			console.warn("discord moderator notification failed");
		}
	}

	private async discordRequest(path: string, init: RequestInit = {}): Promise<Response> {
		const headers = new Headers(init.headers);
		headers.set("Authorization", `Bot ${this.env.DISCORD_TOKEN}`);
		const url = `https://discord.com/api/v10${path}`;
		for (let attempt = 0; attempt < 2; attempt++) {
			const response = await fetch(url, {
				...init,
				headers,
				redirect: "manual",
				signal: AbortSignal.timeout(8_000),
			});
			if (response.status !== 429 || attempt > 0) return response;
			try {
				const data = await response.json() as { retry_after?: number; global?: boolean };
				const wait = Math.ceil((data.retry_after ?? 0) * 1000);
				if (wait <= 0 || wait > 5_000) return response;
				await sleep(wait);
			} catch {
				return response;
			}
		}
		throw new Error("discord request failed");
	}
}

export default {
	async fetch(): Promise<Response> {
		return new Response("Not found", { status: 404 });
	},
	async scheduled(_controller: ScheduledController, env: Env, context: ExecutionContext): Promise<void> {
		const id = env.BOT.idFromName("discord-gateway");
		context.waitUntil(env.BOT.get(id).start().then(() => undefined));
	},
};

