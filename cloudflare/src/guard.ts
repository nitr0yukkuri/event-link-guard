import { readTextLimited } from "./http";

export type Verdict = "NO_MATCH" | "THREAT_MATCH" | "UNKNOWN";
export interface Inspection {
	verdict: Verdict;
	count: number;
	reason: string;
}

const links = /https?:\/\/[^\s<>"`]+/gi;
const hostPattern = /^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?\.[a-z][a-z0-9-]*$/;
const privateHosts = [
	"discord.gg", "forms.gle", "docs.google.com", "drive.google.com", "bit.ly", "t.co",
	"tinyurl.com", "luma.com", "lu.ma",
];
const privatePathParts = ["/invite/", "/invites/", "/token/", "/reset/", "/oauth/", "/auth/", "/share/", "/private/"];

export function extractURLs(content: string): string[] {
	const found = content.match(links) ?? [];
	const result: string[] = [];
	const seen = new Set<string>();
	for (let raw of found) {
		raw = raw.replace(/[、。！？.,!;}\]]+$/u, "");
		while (raw.endsWith(")") && (raw.match(/\(/g)?.length ?? 0) < (raw.match(/\)/g)?.length ?? 0)) {
			raw = raw.slice(0, -1);
		}
		if (!seen.has(raw)) {
			seen.add(raw);
			result.push(raw);
		}
	}
	return result;
}

export function publicURL(raw: string): boolean {
	if (raw.length > 2048 || raw.includes("#") || raw.includes("?")) return false;
	let url: URL;
	try {
		url = new URL(raw);
	} catch {
		return false;
	}
	if (
		(url.protocol !== "http:" && url.protocol !== "https:") ||
		!url.hostname ||
		url.username ||
		url.password ||
		!hostPattern.test(url.hostname.toLowerCase().replace(/\.$/, ""))
	) return false;
	const host = url.hostname.toLowerCase().replace(/\.$/, "");
	if (
		host.includes("..") ||
		[".local", ".internal", ".localhost", ".onion", ".test", ".invalid", ".example", ".home", ".lan", ".corp"].some((suffix) => host.endsWith(suffix)) ||
		privateHosts.includes(host)
	) return false;
	const path = url.pathname.toLowerCase();
	return !privatePathParts.some((part) => path.includes(part));
}

async function digest(value: string): Promise<string> {
	const bytes = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
	return [...new Uint8Array(bytes)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

interface CacheEntry {
	verdict: Verdict;
	expires: number;
	checked: number;
}

const MAX_CACHE_ENTRIES = 4096;
const MAX_CONCURRENT_CHECKS = 4;

export class GoogleSafeBrowsing {
	private readonly cache = new Map<string, CacheEntry>();
	private readonly inFlight = new Map<string, Promise<Verdict>>();
	private readonly waiters: Array<() => void> = [];
	private activeRequests = 0;

	constructor(private readonly key: string) {}

	async check(raw: string): Promise<Verdict> {
		const key = await digest(raw);
		const now = Date.now();
		const cached = this.cache.get(key);
		if (cached && now < cached.expires) {
			if (cached.verdict === "THREAT_MATCH" && now - cached.checked >= 30 * 60_000) return "UNKNOWN";
			return cached.verdict;
		}
		const existing = this.inFlight.get(key);
		if (existing) return existing;

		const request = this.fetchAndCache(raw, key);
		this.inFlight.set(key, request);
		try {
			return await request;
		} finally {
			if (this.inFlight.get(key) === request) this.inFlight.delete(key);
		}
	}

	private async fetchAndCache(raw: string, key: string): Promise<Verdict> {
		await this.acquireSlot();
		try {
			const endpoint = new URL("https://safebrowsing.googleapis.com/v5/urls:search");
			endpoint.searchParams.set("key", this.key);
			endpoint.searchParams.set("urls", raw);
			endpoint.searchParams.set("alt", "json");
			const response = await fetch(endpoint, { signal: AbortSignal.timeout(5_000), redirect: "manual" });
			if (!response.ok) {
				await response.body?.cancel();
				return "UNKNOWN";
			}
			const text = await readTextLimited(response, 1 << 20);
			if (text === undefined) return "UNKNOWN";
			const data = JSON.parse(text) as {
				threats?: Array<{ url?: string; threatTypes?: string[] }>;
				cacheDuration?: string;
			};
			const duration = /^(\\d+(?:\\.\\d+)?)s$/.exec(data.cacheDuration ?? "");
			if (!duration || !Number.isFinite(Number(duration[1])) || (data.threats ?? []).some((threat) => !threat.url || !threat.threatTypes?.length)) return "UNKNOWN";

			const verdict: Verdict = data.threats?.length ? "THREAT_MATCH" : "NO_MATCH";
			const checked = Date.now();
			for (const [hash, entry] of this.cache) {
				if (checked >= entry.expires) this.cache.delete(hash);
			}
			if (this.cache.size >= MAX_CACHE_ENTRIES) {
				const oldest = this.cache.keys().next().value;
				if (oldest !== undefined) this.cache.delete(oldest);
			}
			this.cache.set(key, { verdict, checked, expires: checked + Number(duration[1]) * 1000 });
			return verdict;
		} catch {
			return "UNKNOWN";
		} finally {
			this.releaseSlot();
		}
	}

	private async acquireSlot(): Promise<void> {
		if (this.activeRequests < MAX_CONCURRENT_CHECKS) {
			this.activeRequests++;
			return;
		}
		await new Promise<void>((resolve) => this.waiters.push(resolve));
	}

	private releaseSlot(): void {
		const next = this.waiters.shift();
		if (next) next();
		else this.activeRequests--;
	}

	async inspect(content: string): Promise<Inspection> {
		const urls = extractURLs(content);
		if (!urls.length) return { verdict: "NO_MATCH", count: 0, reason: "" };
		if (urls.length > 8) return { verdict: "UNKNOWN", count: urls.length, reason: "too_many_urls" };

		const publicUrls = urls.filter(publicURL);
		let unknown = publicUrls.length === urls.length ? "" : "privacy_or_unsupported_url";
		const verdicts = await Promise.all(publicUrls.map((raw) => this.check(raw)));
		if (verdicts.includes("THREAT_MATCH")) {
			return { verdict: "THREAT_MATCH", count: urls.length, reason: "google_threat_match" };
		}
		if (verdicts.includes("UNKNOWN")) unknown = "provider_unavailable";
		return unknown ? { verdict: "UNKNOWN", count: urls.length, reason: unknown } : { verdict: "NO_MATCH", count: urls.length, reason: "" };
	}
}
