import { extractURLs } from "./guard";

export type SpamReason = "message_burst" | "repeat_text" | "repeat_url";
export interface SpamResult {
	reason?: SpamReason;
	count: number;
	alert: boolean;
	duplicate: boolean;
	capacityExceeded: boolean;
}
interface Event {
	id: string;
	at: number;
	text?: string;
	urls: string[];
}
interface UserState {
	events: Event[];
	lastAlert: number;
	lastSeen: number;
}

const BURST_MS = 5_000;
const TEXT_MS = 20_000;
const URL_MS = 30_000;
const ALERT_MS = 30_000;
const MAX_USERS = 1024;
const MAX_EVENTS = 64;
const MAX_URLS = 8;

async function digest(value: string): Promise<string> {
	const bytes = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
	return [...new Uint8Array(bytes)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

async function urlKeys(content: string): Promise<string[]> {
	const normalized: string[] = [];
	const seen = new Set<string>();
	for (const raw of extractURLs(content)) {
		try {
			const url = new URL(raw);
			url.protocol = url.protocol.toLowerCase();
			url.host = url.host.toLowerCase();
			url.hash = "";
			const value = url.toString();
			if (!seen.has(value)) {
				seen.add(value);
				normalized.push(value);
			}
			if (normalized.length === MAX_URLS) break;
		} catch {
			// Malformed URLs do not contribute to a spam match.
		}
	}
	return [...new Set(await Promise.all(normalized.map(digest)))];
}

export class SpamDetector {
	private readonly users = new Map<string, UserState>();
	private lastCleanup = 0;

	async observe(userId: string, messageId: string, content: string, now = Date.now()): Promise<SpamResult> {
		if (!userId || !messageId) return { count: 0, alert: false, duplicate: false, capacityExceeded: false };
		const normalized = content.toLowerCase().trim().split(/\s+/u).filter(Boolean).join(" ");
		const [text, urls] = await Promise.all([
			normalized ? digest(normalized) : Promise.resolve(undefined),
			urlKeys(content),
		]);
		const event: Event = {
			id: messageId,
			at: now,
			...(text ? { text } : {}),
			urls,
		};

		if (!this.lastCleanup || now - this.lastCleanup >= URL_MS) {
			for (const [id, state] of this.users) {
				if (now - state.lastSeen >= URL_MS && (!state.lastAlert || now - state.lastAlert >= ALERT_MS)) this.users.delete(id);
			}
			this.lastCleanup = now;
		}

		let state = this.users.get(userId);
		if (!state) {
			if (this.users.size >= MAX_USERS) {
				return { count: 0, alert: false, duplicate: false, capacityExceeded: true };
			}
			state = { events: [], lastAlert: 0, lastSeen: now };
			this.users.set(userId, state);
		}
		state.events = state.events.filter((old) => now - old.at < URL_MS);
		if (state.events.some((old) => old.id === messageId)) {
			return { count: 0, alert: false, duplicate: true, capacityExceeded: false };
		}
		state.lastSeen = now;
		if (state.events.length >= MAX_EVENTS) state.events.shift();
		state.events.push(event);

		const burst = state.events.filter((old) => now - old.at < BURST_MS).length;
		const repeatedText = event.text
			? state.events.filter((old) => now - old.at < TEXT_MS && old.text === event.text).length
			: 0;
		let repeatedURL = 0;
		for (const target of event.urls) {
			const count = state.events.filter((old) => now - old.at < URL_MS && old.urls.includes(target)).length;
			repeatedURL = Math.max(repeatedURL, count);
		}

		let reason: SpamReason | undefined;
		let count = 0;
		if (burst >= 6) {
			reason = "message_burst";
			count = burst;
		} else if (repeatedText >= 4) {
			reason = "repeat_text";
			count = repeatedText;
		} else if (repeatedURL >= 4) {
			reason = "repeat_url";
			count = repeatedURL;
		} else {
			return { count: 0, alert: false, duplicate: false, capacityExceeded: false };
		}

		const alert = !state.lastAlert || now - state.lastAlert >= ALERT_MS;
		if (alert) state.lastAlert = now;
		return { reason, count, alert, duplicate: false, capacityExceeded: false };
	}
}

