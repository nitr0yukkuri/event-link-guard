import { Verdict, parseProviderDuration } from "./core.mjs";

const ENDPOINT = "https://safebrowsing.googleapis.com/v5/urls:search";
const MAX_RESPONSE_BYTES = 1 << 20;
const MAX_CACHE_ENTRIES = 4096;

async function readLimited(response) {
	if (!response.body) return "";
	const reader = response.body.getReader();
	const chunks = [];
	let total = 0;
	try {
		while (true) {
			const { done, value } = await reader.read();
			if (done) break;
			total += value.byteLength;
			if (total > MAX_RESPONSE_BYTES) {
				await reader.cancel();
				throw new Error("response_too_large");
			}
			chunks.push(value);
		}
	} finally {
		reader.releaseLock();
	}
	const joined = new Uint8Array(total);
	let offset = 0;
	for (const chunk of chunks) {
		joined.set(chunk, offset);
		offset += chunk.byteLength;
	}
	return new TextDecoder().decode(joined);
}

export class GoogleSafeBrowsing {
	constructor(key, now = () => Date.now()) {
		this.key = key;
		this.now = now;
		this.cache = new Map();
	}

	async check(raw, deadlineAt = Number.POSITIVE_INFINITY) {
		if (!this.key) return Verdict.Unknown;
		try {
			const remaining = deadlineAt - Date.now();
			if (remaining <= 0) return Verdict.Unknown;
			const now = this.now();
			const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(raw));
			const cacheKey = [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
			const cached = this.cache.get(cacheKey);
			if (cached && now < cached.expires) {
				if (cached.verdict === Verdict.Threat && now - cached.checked >= 30 * 60_000) return Verdict.Unknown;
				return cached.verdict;
			}
			const url = new URL(ENDPOINT);
			url.searchParams.set("key", this.key);
			url.searchParams.set("urls", raw);
			const response = await fetch(url, { redirect: "manual", signal: AbortSignal.timeout(Math.max(1, Math.min(5000, remaining))) });
			if (response.status !== 200) return Verdict.Unknown;
			const length = Number(response.headers.get("content-length"));
			if (Number.isFinite(length) && length > MAX_RESPONSE_BYTES) return Verdict.Unknown;
			const data = JSON.parse(await readLimited(response));
			const threats = data.threats ?? [];
			if (!Array.isArray(threats) || typeof data.cacheDuration !== "string") return Verdict.Unknown;
			const ttl = parseProviderDuration(data.cacheDuration);
			if (ttl === null) return Verdict.Unknown;
			let verdict = Verdict.NoMatch;
			for (const threat of threats) {
				if (typeof threat?.url !== "string" || !threat.url || !Array.isArray(threat.threatTypes) || threat.threatTypes.length === 0) return Verdict.Unknown;
				verdict = Verdict.Threat;
			}
			const checked = this.now();
			for (const [key, entry] of this.cache) if (checked >= entry.expires) this.cache.delete(key);
			if (this.cache.size >= MAX_CACHE_ENTRIES) return Verdict.Unknown;
			this.cache.set(cacheKey, { verdict, expires: checked + ttl, checked });
			return verdict;
		} catch {
			return Verdict.Unknown;
		}
	}
}

