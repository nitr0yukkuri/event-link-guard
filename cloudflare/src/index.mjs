import { DurableObject } from "cloudflare:workers";
import { extractLinks, inspectLinks, Verdict, urlDecision } from "./core.mjs";
import { GoogleSafeBrowsing } from "./safe-browsing.mjs";
import { isInternshipAd, SpamDetector, spamDecision, SpamReason } from "./spam.mjs";

const DISCORD_API = "https://discord.com/api/v10";
const DISCORD_USER_AGENT = "DiscordBot (https://github.com/nitr0yukkuri/event-link-guard, 0.3.0)";
const MESSAGE_CONTENT_INTENTS = (1 << 9) | (1 << 15);
const MAX_GATEWAY_EVENTS = 256;
const MAX_URL_JOBS = 64;
const MAX_SPAM_JOBS = 128;
const MAX_U64 = (1n << 64n) - 1n;

function validId(value) {
	if (!/^[1-9]\d*$/u.test(value)) return false;
	try { return BigInt(value) <= MAX_U64; } catch { return false; }
}

function parseChannels(value) {
	const channels = new Set(value.split(",").map((part) => part.trim()).filter(Boolean));
	for (const id of channels) if (!validId(id)) throw new Error("invalid monitored channel ID");
	return channels;
}

function parseBoolean(env, name, fallback) {
	const value = env[name];
	if (value === undefined || value === "") return fallback;
	if (value === "true") return true;
	if (value === "false") return false;
	throw new Error(`${name} must be true or false`);
}

function loadConfig(env) {
	const token = env.DISCORD_TOKEN || "";
	const googleKey = env.GOOGLE_API_KEY || "";
	const guildId = (env.DISCORD_GUILD_ID || "").trim();
	const logChannelId = (env.DISCORD_LOG_CHANNEL_ID || "").trim();
	const urlChannels = parseChannels(env.DISCORD_CHANNEL_IDS || "");
	const spamChannels = (env.SPAM_CHANNEL_IDS || "").trim()
		? parseChannels(env.SPAM_CHANNEL_IDS)
		: new Set(urlChannels);
	if (!token || !googleKey || !validId(guildId) || !validId(logChannelId)) throw new Error("missing credentials or invalid Discord IDs");
	for (const channels of [urlChannels, spamChannels]) {
		if (!channels.size || channels.has(logChannelId)) throw new Error("empty channel list or monitored log channel");
	}
	if (parseBoolean(env, "ACK_URL_SHARING", false) !== true) throw new Error("review privacy notice and set ACK_URL_SHARING=true before starting");
	return {
		token,
		googleKey,
		guildId,
		logChannelId,
		urlChannels,
		spamChannels,
		enforceURL: parseBoolean(env, "ENFORCE", false),
		enforceSpam: parseBoolean(env, "SPAM_ENFORCE", false),
		enforceInternshipAd: parseBoolean(env, "INTERNSHIP_AD_ENFORCE", true),
	};
}

function messageRef(channelId, messageId) {
	return { channelId: String(channelId || ""), messageId: String(messageId || "") };
}

function eligible(message) {
	return Boolean(message?.channelId && message?.messageId && message?.userId && !message.automated);
}

function fromGatewayMessage(message) {
	return {
		...messageRef(message?.channel_id, message?.id),
		guildId: String(message?.guild_id || ""),
		userId: String(message?.author?.id || ""),
		content: typeof message?.content === "string" ? message.content : "",
		automated: Boolean(message?.webhook_id || message?.author?.bot),
	};
}

function describeError(error) {
	if (error instanceof Error) return error.message.slice(0, 160);
	return "unknown_error";
}

/**
 * One Durable Object owns the Discord Gateway connection for this bot.
 * Outbound sockets cannot use WebSocket hibernation, so heartbeat timers keep it active.
 */
export class EventLinkGuardBot extends DurableObject {
	constructor(ctx, env) {
		super(ctx, env);
		this.env = env;
		this.config = null;
		this.configSnapshot = null;
		this.checker = null;
		this.detector = new SpamDetector();
		this.socket = null;
		this.socketToken = null;
		this.connecting = null;
		this.heartbeatTimer = null;
		this.reconnectTimer = null;
		this.heartbeatInterval = 0;
		this.awaitingHeartbeatAck = false;
		this.reconnectAttempt = 0;
		this.fatalGatewayError = false;
		this.fatalGatewayAt = 0;
		this.session = null;
		this.sessionLoaded = false;
		this.lastPersistedAt = 0;
		this.gatewayEvents = [];
		this.processingGatewayEvents = false;
		this.urlJobs = [];
		this.processingURLJobs = false;
		this.spamJobs = [];
		this.processingSpamJobs = false;
	}

	#getConfig() {
		const names = ["DISCORD_TOKEN", "GOOGLE_API_KEY", "DISCORD_GUILD_ID", "DISCORD_CHANNEL_IDS", "SPAM_CHANNEL_IDS", "DISCORD_LOG_CHANNEL_ID", "ACK_URL_SHARING", "ENFORCE", "SPAM_ENFORCE", "INTERNSHIP_AD_ENFORCE"];
		const nextSnapshot = names.map((name) => String(this.env[name] || ""));
		const changed = !this.configSnapshot || nextSnapshot.some((value, index) => value !== this.configSnapshot[index]);
		if (changed) {
			this.config = loadConfig(this.env);
			this.checker = new GoogleSafeBrowsing(this.config.googleKey);
			this.configSnapshot = nextSnapshot;
			this.fatalGatewayError = false;
		}
		return this.config;
	}

	async ensureConnected() {
		let config;
		try {
			config = this.#getConfig();
		} catch (error) {
			const activeSocket = this.socket;
			this.socket = null;
			this.socketToken = null;
			this.#clearHeartbeat();
			if (activeSocket && [WebSocket.CONNECTING, WebSocket.OPEN].includes(activeSocket.readyState)) activeSocket.close(4000, "bot configuration invalid");
			console.error("Discord bot startup blocked:", describeError(error));
			return "configuration_required";
		}
		if (this.fatalGatewayError && Date.now() - this.fatalGatewayAt < 5 * 60_000) return "gateway_configuration_rejected";
		if (this.fatalGatewayError) this.fatalGatewayError = false;
		if (this.socket && [WebSocket.CONNECTING, WebSocket.OPEN].includes(this.socket.readyState)) {
			if (this.socketToken !== config.token) {
				this.socket.close(4000, "bot token changed");
				return "restarting_with_updated_token";
			}
			return "connected_or_connecting";
		}
		if (this.reconnectTimer || this.connecting) return "retry_scheduled_or_connecting";
		this.connecting = this.#connectGateway(config).finally(() => { this.connecting = null; });
		this.ctx.waitUntil(this.connecting.catch((error) => {
			console.error("Discord Gateway connection failed:", describeError(error));
			this.#scheduleReconnect();
		}));
		return "connection_started";
	}

	async #connectGateway(config) {
		if (!this.sessionLoaded) {
			this.session = await this.ctx.storage.get("gateway-session") || null;
			this.sessionLoaded = true;
		}
		let baseURL = this.session?.resumeGatewayURL;
		if (baseURL && !/^wss:\/\//iu.test(baseURL)) {
			this.session = null;
			this.sessionLoaded = true;
			await this.ctx.storage.delete("gateway-session");
			baseURL = null;
		}
		if (!baseURL) {
			const response = await fetch(`${DISCORD_API}/gateway/bot`, {
				headers: {
					Authorization: `Bot ${config.token}`,
					"User-Agent": DISCORD_USER_AGENT,
				},
				signal: AbortSignal.timeout(8000),
				redirect: "manual",
			});
			if (!response.ok) throw new Error(`discord_gateway_discovery_http_${response.status}`);
			const data = await response.json();
			if (typeof data.url !== "string" || !/^wss:\/\//iu.test(data.url)) throw new Error("discord_gateway_url_invalid");
			baseURL = data.url;
		}
		const gatewayURL = new URL(baseURL);
		gatewayURL.searchParams.set("v", "10");
		gatewayURL.searchParams.set("encoding", "json");
		const socket = new WebSocket(gatewayURL.toString());
		this.socket = socket;
		this.socketToken = config.token;
		socket.addEventListener("open", () => console.info("Discord Gateway socket opened"));
		socket.addEventListener("message", (event) => {
			this.ctx.waitUntil(this.#receiveGatewayFrame(socket, event.data).catch((error) => {
				console.error("Discord Gateway frame failed:", describeError(error));
			}));
		});
		socket.addEventListener("error", () => console.error("Discord Gateway socket error"));
		socket.addEventListener("close", (event) => {
			if (this.socket !== socket) return;
			this.socket = null;
			this.socketToken = null;
			this.#clearHeartbeat();
			console.warn("Discord Gateway closed", event.code);
			if ([4004, 4010, 4011, 4012, 4013, 4014].includes(event.code)) {
				this.fatalGatewayError = true;
				this.fatalGatewayAt = Date.now();
				console.error("Discord Gateway rejected configuration; fix the token, intents, or shard settings and redeploy");
				return;
			}
			const clearSession = [4003, 4007, 4009].includes(event.code) ? this.#discardSession() : Promise.resolve();
			this.ctx.waitUntil(clearSession.then(() => this.#scheduleReconnect()));
		});
	}

	async #receiveGatewayFrame(socket, frame) {
		if (this.socket !== socket) return;
		let text;
		if (typeof frame === "string") text = frame;
		else if (frame instanceof ArrayBuffer) text = new TextDecoder().decode(frame);
		else if (typeof Blob !== "undefined" && frame instanceof Blob) text = await frame.text();
		else throw new Error("discord_gateway_frame_type_invalid");
		const packet = JSON.parse(text);
		if (packet.op === 10) {
			const interval = Number(packet.d?.heartbeat_interval);
			if (!Number.isFinite(interval) || interval < 1000) throw new Error("discord_heartbeat_interval_invalid");
			this.#startHeartbeat(socket, interval);
			this.#identifyOrResume(socket);
			return;
		}
		if (packet.op === 11) {
			this.awaitingHeartbeatAck = false;
			return;
		}
		if (packet.op === 1) {
			this.#sendHeartbeat(socket, true);
			return;
		}
		if (packet.op === 7) {
			socket.close(4000, "Discord requested reconnect");
			return;
		}
		if (packet.op === 9) {
			if (!packet.d) {
				await this.#discardSession();
			}
			socket.close(4000, "Discord invalidated session");
			return;
		}
		if (packet.op !== 0) return;
		if (Number.isSafeInteger(packet.s)) {
			if (!this.session) this.session = {};
			this.session.sequence = packet.s;
		}
		if (packet.t === "READY") {
			this.session = {
				...this.session,
				sessionId: packet.d?.session_id,
				resumeGatewayURL: packet.d?.resume_gateway_url,
			};
			this.reconnectAttempt = 0;
			await this.#persistSession(true);
			console.info("Discord Gateway session ready");
		} else if (packet.t === "RESUMED") {
			this.reconnectAttempt = 0;
			console.info("Discord Gateway session resumed");
		}
		if (packet.t === "MESSAGE_CREATE" || packet.t === "MESSAGE_UPDATE") {
			this.#enqueueGatewayEvent(packet.t, packet.d);
		}
		await this.#persistSession(false);
	}

	#identifyOrResume(socket) {
		if (socket !== this.socket || socket.readyState !== WebSocket.OPEN) return;
		const config = this.#getConfig();
		if (this.session?.sessionId && Number.isSafeInteger(this.session.sequence)) {
			socket.send(JSON.stringify({ op: 6, d: { token: config.token, session_id: this.session.sessionId, seq: this.session.sequence } }));
			return;
		}
		socket.send(JSON.stringify({
			op: 2,
			d: {
				token: config.token,
				intents: MESSAGE_CONTENT_INTENTS,
				properties: { os: "linux", browser: "event-link-guard", device: "event-link-guard" },
			},
		}));
	}

	#startHeartbeat(socket, interval) {
		this.#clearHeartbeat();
		this.heartbeatInterval = interval;
		const jitter = Math.floor(Math.random() * interval);
		this.heartbeatTimer = setTimeout(() => {
			this.#sendHeartbeat(socket);
			this.heartbeatTimer = setInterval(() => this.#sendHeartbeat(socket), interval);
		}, jitter);
	}

	#sendHeartbeat(socket, forced = false) {
		if (this.socket !== socket || socket.readyState !== WebSocket.OPEN) return;
		if (this.awaitingHeartbeatAck && !forced) {
			console.warn("Discord Gateway heartbeat acknowledgement missing; reconnecting");
			socket.close(4000, "heartbeat acknowledgement missing");
			return;
		}
		this.awaitingHeartbeatAck = true;
		socket.send(JSON.stringify({ op: 1, d: Number.isSafeInteger(this.session?.sequence) ? this.session.sequence : null }));
	}

	#clearHeartbeat() {
		if (this.heartbeatTimer) {
			clearTimeout(this.heartbeatTimer);
			clearInterval(this.heartbeatTimer);
		}
		this.heartbeatTimer = null;
		this.heartbeatInterval = 0;
		this.awaitingHeartbeatAck = false;
	}

	#scheduleReconnect() {
		if (this.reconnectTimer || this.fatalGatewayError) return;
		const base = Math.min(60_000, 1000 * 2 ** Math.min(this.reconnectAttempt++, 6));
		const delay = base + Math.floor(Math.random() * 1000);
		this.reconnectTimer = setTimeout(() => {
			this.reconnectTimer = null;
			this.ctx.waitUntil(this.ensureConnected());
		}, delay);
	}

	async #persistSession(force) {
		if (!this.session?.sessionId || !Number.isSafeInteger(this.session.sequence)) return;
		const now = Date.now();
		if (!force && now - this.lastPersistedAt < 5000) return;
		this.lastPersistedAt = now;
		await this.ctx.storage.put("gateway-session", this.session);
	}

	async #discardSession() {
		this.session = null;
		this.sessionLoaded = true;
		await this.ctx.storage.delete("gateway-session");
	}

	#enqueueGatewayEvent(type, data) {
		if (this.gatewayEvents.length >= MAX_GATEWAY_EVENTS) {
			console.warn("Discord Gateway moderation queue full; event dropped", data?.id || "unknown");
			return;
		}
		this.gatewayEvents.push({ type, data });
		if (this.processingGatewayEvents) return;
		this.processingGatewayEvents = true;
		this.ctx.waitUntil(this.#drainGatewayEvents());
	}

	async #drainGatewayEvents() {
		try {
			while (this.gatewayEvents.length) {
				const event = this.gatewayEvents.shift();
				try {
					if (event.type === "MESSAGE_CREATE") await this.#onCreate(fromGatewayMessage(event.data));
					else await this.#onEdit(String(event.data?.guild_id || ""), messageRef(event.data?.channel_id, event.data?.id));
				} catch (error) {
					console.error("Discord moderation event failed:", describeError(error));
				}
			}
		} finally {
			this.processingGatewayEvents = false;
			if (this.gatewayEvents.length) this.#enqueueGatewayEventDrain();
		}
	}

	#enqueueGatewayEventDrain() {
		if (this.processingGatewayEvents) return;
		this.processingGatewayEvents = true;
		this.ctx.waitUntil(this.#drainGatewayEvents());
	}

	async #onCreate(message) {
		const config = this.#getConfig();
		if (message.guildId !== config.guildId || !eligible(message)) return;
		if (config.spamChannels.has(message.channelId)) {
			const result = await this.detector.observe(message.userId, message.messageId, message.content);
			if (result.duplicate) return;
			if (result.capacityExceeded) console.warn("spam detector capacity exceeded");
			if (result.reason) console.info("spam detection", message.messageId, result.reason, result.count);
			const decision = spamDecision(result, config.enforceSpam, config.enforceInternshipAd);
			if (decision.delete || decision.notify) this.#enqueueSpamJob({ ref: message, userId: message.userId, result });
		}
		if (config.urlChannels.has(message.channelId) && extractLinks(message.content).length > 0) {
			this.#enqueueURLJob(messageRef(message.channelId, message.messageId));
		}
	}

	async #onEdit(guildId, ref) {
		const config = this.#getConfig();
		if (guildId !== config.guildId || !config.urlChannels.has(ref.channelId) || !ref.messageId) return;
		this.#enqueueURLJob(ref);
	}

	#enqueueURLJob(ref) {
		if (this.urlJobs.length >= MAX_URL_JOBS) {
			console.warn("URL inspection queue full; message skipped", ref.messageId);
			return;
		}
		this.urlJobs.push(ref);
		if (this.processingURLJobs) return;
		this.processingURLJobs = true;
		this.ctx.waitUntil(this.#drainURLJobs());
	}

	async #drainURLJobs() {
		try {
			while (this.urlJobs.length) {
				const ref = this.urlJobs.shift();
				try { await this.#processURL(ref); }
				catch (error) { console.warn("URL inspection failed", ref.messageId, describeError(error)); }
			}
		} finally {
			this.processingURLJobs = false;
			if (this.urlJobs.length) this.#enqueueURLJobDrain();
		}
	}

	#enqueueURLJobDrain() {
		if (this.processingURLJobs) return;
		this.processingURLJobs = true;
		this.ctx.waitUntil(this.#drainURLJobs());
	}

	#enqueueSpamJob(job) {
		if (this.spamJobs.length >= MAX_SPAM_JOBS) {
			console.warn("spam action queue full; message skipped", job.ref.messageId);
			return;
		}
		this.spamJobs.push(job);
		if (this.processingSpamJobs) return;
		this.processingSpamJobs = true;
		this.ctx.waitUntil(this.#drainSpamJobs());
	}

	async #drainSpamJobs() {
		try {
			while (this.spamJobs.length) {
				const job = this.spamJobs.shift();
				try { await this.#processSpam(job); }
				catch (error) { console.warn("spam action failed", job.ref.messageId, describeError(error)); }
			}
		} finally {
			this.processingSpamJobs = false;
			if (this.spamJobs.length) this.#enqueueSpamJobDrain();
		}
	}

	#enqueueSpamJobDrain() {
		if (this.processingSpamJobs) return;
		this.processingSpamJobs = true;
		this.ctx.waitUntil(this.#drainSpamJobs());
	}

	async #processSpam(job) {
		const config = this.#getConfig();
		const decision = spamDecision(job.result, config.enforceSpam, config.enforceInternshipAd);
		let outcome = "retained";
		if (decision.delete && job.result.reason === SpamReason.InternshipAd) {
			const current = await this.#readMessage(job.ref, config);
			outcome = current && current.userId === job.userId && isInternshipAd(current.content)
				? await this.#delete(job.ref)
				: "changed_or_unavailable";
		} else if (decision.delete) {
			outcome = await this.#delete(job.ref);
		}
		this.#report({
			...job.ref,
			userId: job.userId,
			kind: "spam",
			reason: job.result.reason,
			count: job.result.count,
			outcome,
		}, decision.notify);
	}

	async #processURL(ref) {
		const config = this.#getConfig();
		if (!config.urlChannels.has(ref.channelId)) return;
		const current = await this.#readMessage(ref, config);
		if (!current) return;
		const deadlineAt = Date.now() + 12_000;
		const result = await inspectLinks(current.content, (url) => this.checker.check(url, deadlineAt));
		const decision = urlDecision(result.verdict, config.enforceURL);
		if (!decision.delete && !decision.notify) return;
		let outcome = "retained";
		if (decision.delete) {
			const latest = await this.#readMessage(ref, config);
			if (latest && latest.userId === current.userId && latest.content === current.content) outcome = await this.#delete(ref);
			else outcome = "changed_or_unavailable";
		}
		this.#report({ ...ref, userId: current.userId, kind: result.verdict, reason: result.reason, count: result.count, outcome }, decision.notify);
	}

	async #discordRequest(config, method, path, body) {
		const response = await fetch(`${DISCORD_API}${path}`, {
			method,
			headers: {
				Authorization: `Bot ${config.token}`,
				"User-Agent": DISCORD_USER_AGENT,
				...(body === undefined ? {} : { "Content-Type": "application/json" }),
			},
			...(body === undefined ? {} : { body: JSON.stringify(body) }),
			signal: AbortSignal.timeout(5000),
			redirect: "manual",
		});
		if (response.status === 404 && (method === "GET" || method === "DELETE")) return null;
		if (response.status === 204) return null;
		if (!response.ok) throw new Error(`discord_rest_${method.toLowerCase()}_http_${response.status}`);
		return response.json();
	}

	async #readMessage(ref, config) {
		const channelId = encodeURIComponent(ref.channelId);
		const messageId = encodeURIComponent(ref.messageId);
		const data = await this.#discordRequest(config, "GET", `/channels/${channelId}/messages/${messageId}`);
		if (!data || data.id !== ref.messageId || data.channel_id !== ref.channelId) return null;
		if (data.guild_id && data.guild_id !== config.guildId) return null;
		if (!data.author?.id || data.author.bot || data.webhook_id) return null;
		return { userId: data.author.id, content: typeof data.content === "string" ? data.content : "" };
	}

	async #delete(ref) {
		const config = this.#getConfig();
		try {
			await this.#discordRequest(config, "DELETE", `/channels/${encodeURIComponent(ref.channelId)}/messages/${encodeURIComponent(ref.messageId)}`);
			return "deleted_or_already_absent";
		} catch {
			return "delete_failed";
		}
	}

	#report(audit, notify) {
		console.info("moderation action", audit.messageId, audit.kind, audit.reason, audit.outcome);
		if (!notify) return;
		const config = this.#getConfig();
		const content = [
			`検知: ${audit.kind} / ${audit.outcome}`,
			`channel: \`${audit.channelId}\` message: \`${audit.messageId}\` user: \`${audit.userId}\``,
			`reason: \`${audit.reason}\` count: ${audit.count}`,
			...(audit.kind === Verdict.Threat ? ["危険な可能性があります。検知の正確性は保証されません。 Advisory provided by Google: <https://developers.google.com/safe-browsing/v4/advisory>"] : []),
		].join("\n").slice(0, 1900);
		this.ctx.waitUntil(this.#discordRequest(config, "POST", `/channels/${encodeURIComponent(config.logChannelId)}/messages`, {
			content,
			allowed_mentions: { parse: [] },
		}).catch((error) => console.warn("audit notification failed", audit.messageId, describeError(error))));
	}
}

export default {
	async scheduled(_controller, env, ctx) {
		const id = env.BOT.idFromName("event-link-guard-primary");
		ctx.waitUntil(env.BOT.get(id).ensureConnected().catch((error) => {
			console.error("Discord bot supervisor failed:", describeError(error));
		}));
	},
	async fetch() {
		return new Response("Not Found", { status: 404 });
	},
};

