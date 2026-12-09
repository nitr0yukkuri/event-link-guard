import { extractLinks } from "./core.mjs";

const BURST_WINDOW = 5_000;
const TEXT_WINDOW = 20_000;
const URL_WINDOW = 30_000;
const ALERT_WINDOW = 30_000;
const MAX_USERS = 1024;
const MAX_EVENTS = 64;
const MAX_URLS = 8;

const ENGLISH_INTERNSHIP = /\b(?:internship|intern)\b/iu;
const ENGLISH_RECRUITMENT = /\b(?:recruit(?:ment|ing)?|apply|applications?|hiring|hire|sign\s+up)\b/iu;

export const SpamReason = Object.freeze({
	Burst: "message_burst",
	RepeatText: "repeat_text",
	RepeatURL: "repeat_url",
	InternshipAd: "internship_ad",
});

function normalize(value) {
	return value.toLowerCase().trim().split(/\s+/u).filter(Boolean).join(" ");
}

export function isInternshipAd(content) {
	const normalized = normalize(content);
	if (!normalized.includes("インターン") && !ENGLISH_INTERNSHIP.test(normalized)) return false;
	return ["募集", "応募", "エントリー", "申し込", "申込", "求人", "採用"].some((term) => normalized.includes(term)) || ENGLISH_RECRUITMENT.test(normalized);
}

async function sha256(value) {
	const bytes = new TextEncoder().encode(value);
	const digest = await crypto.subtle.digest("SHA-256", bytes);
	return [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

async function urlKeys(content) {
	const seen = new Set();
	const result = [];
	for (const raw of extractLinks(content)) {
		let parsed;
		try { parsed = new URL(raw); } catch { continue; }
		parsed.hash = "";
		const key = await sha256(parsed.toString());
		if (!seen.has(key)) {
			seen.add(key);
			result.push(key);
		}
		if (result.length === MAX_URLS) break;
	}
	return result;
}

export class SpamDetector {
	constructor(now = () => Date.now()) {
		this.users = new Map();
		this.now = now;
		this.lastCleanup = 0;
	}

	async observe(userId, messageId, content) {
		if (!userId || !messageId) return {};
		const text = normalize(content);
		const event = {
			id: messageId,
			at: this.now(),
			text: text ? await sha256(text) : "",
			urls: await urlKeys(content),
		};
		const now = this.now();
		event.at = now;
		if (now - this.lastCleanup >= URL_WINDOW) {
			for (const [id, user] of this.users) {
				if (now - user.lastSeen >= URL_WINDOW && (!user.lastAlert || now - user.lastAlert >= ALERT_WINDOW)) this.users.delete(id);
			}
			this.lastCleanup = now;
		}
		let user = this.users.get(userId);
		if (!user) {
			if (this.users.size >= MAX_USERS) return { capacityExceeded: true };
			user = { events: [], lastAlert: 0, lastSeen: now };
			this.users.set(userId, user);
		}
		user.events = user.events.filter((old) => now - old.at < URL_WINDOW);
		if (user.events.some((old) => old.id === messageId)) return { duplicate: true };
		user.lastSeen = now;
		if (user.events.length >= MAX_EVENTS) user.events.shift();
		user.events.push(event);

		if (isInternshipAd(content)) return this.#alert(user, { reason: SpamReason.InternshipAd, count: 1 }, now);

		let burst = 0;
		let repeatedText = 0;
		const urlCounts = new Map();
		for (const old of user.events) {
			const age = now - old.at;
			if (age < BURST_WINDOW) burst++;
			if (age < TEXT_WINDOW && event.text && old.text === event.text) repeatedText++;
			for (const oldURL of old.urls) if (event.urls.includes(oldURL)) urlCounts.set(oldURL, (urlCounts.get(oldURL) || 0) + 1);
		}
		const maxURLCount = Math.max(0, ...urlCounts.values());
		if (burst >= 6) return this.#alert(user, { reason: SpamReason.Burst, count: burst }, now);
		if (repeatedText >= 4) return this.#alert(user, { reason: SpamReason.RepeatText, count: repeatedText }, now);
		if (maxURLCount >= 4) return this.#alert(user, { reason: SpamReason.RepeatURL, count: maxURLCount }, now);
		return {};
	}

	#alert(user, result, now) {
		if (!user.lastAlert || now - user.lastAlert >= ALERT_WINDOW) {
			user.lastAlert = now;
			return { ...result, alert: true };
		}
		return result;
	}
}

export function spamDecision(result, enforceSpam, enforceInternshipAd) {
	if (!result.reason || result.duplicate || result.capacityExceeded) return { delete: false, notify: false };
	if (result.reason === SpamReason.InternshipAd) return { delete: enforceInternshipAd, notify: Boolean(result.alert) };
	return { delete: enforceSpam, notify: Boolean(result.alert) };
}


