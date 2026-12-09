const URL_PATTERN = /https?:\/\/[^\s<>"\x60]+/gi;
const PRIVATE_PATHS = ["/invite/", "/invites/", "/token/", "/reset/", "/oauth/", "/auth/", "/share/", "/private/"];
const PRIVATE_HOSTS = new Set([
	"discord.gg", "forms.gle", "docs.google.com", "drive.google.com", "bit.ly",
	"t.co", "tinyurl.com", "luma.com", "lu.ma",
]);
const INVALID_SUFFIXES = [
	".local", ".internal", ".localhost", ".onion", ".test", ".invalid",
	".example", ".home", ".lan", ".corp",
];

export const Verdict = Object.freeze({
	NoMatch: "NO_MATCH",
	Threat: "THREAT_MATCH",
	Unknown: "UNKNOWN",
});

export function extractLinks(content) {
	const result = [];
	const seen = new Set();
	for (const match of content.matchAll(new RegExp(URL_PATTERN.source, URL_PATTERN.flags))) {
		let raw = match[0].replace(/(?:、|。|！|？|\.|,|!|;|\]|\})+$/u, "");
		while (raw.endsWith(")") && count(raw, ")") > count(raw, "(")) raw = raw.slice(0, -1);
		if (raw && !seen.has(raw)) {
			seen.add(raw);
			result.push(raw);
		}
	}
	return result;
}

function count(value, target) {
	let total = 0;
	for (const character of value) if (character === target) total++;
	return total;
}

// This deliberately rejects ambiguous or privacy-sensitive URLs before forwarding them.
export function publicUrl(raw) {
	if (raw.length > 2048 || raw.includes("?") || raw.includes("#")) return false;
	let url;
	try {
		url = new URL(raw);
	} catch {
		return false;
	}
	if (!/^https?:$/iu.test(url.protocol) || !url.hostname || url.username || url.password) return false;
	const host = url.hostname.toLowerCase().replace(/\.$/u, "");
	if (!host.includes(".") || host.includes("..") || host.includes("xn--")) return false;
	if (!/^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?\.[a-z][a-z0-9-]*$/u.test(host)) return false;
	if (INVALID_SUFFIXES.some((suffix) => host.endsWith(suffix))) return false;
	if (PRIVATE_HOSTS.has(host)) return false;
	const path = url.pathname.toLowerCase();
	if (PRIVATE_PATHS.some((part) => path.includes(part))) return false;
	return true;
}

export async function inspectLinks(content, check) {
	const urls = extractLinks(content);
	const result = { verdict: Verdict.NoMatch, count: urls.length, reason: "" };
	if (urls.length > 8) return { verdict: Verdict.Unknown, count: urls.length, reason: "too_many_urls" };
	for (const raw of urls) {
		if (!publicUrl(raw)) {
			result.verdict = Verdict.Unknown;
			result.reason = "privacy_or_unsupported_url";
			continue;
		}
		const verdict = await check(raw);
		if (verdict === Verdict.Threat) return { verdict, count: urls.length, reason: "google_threat_match" };
		if (verdict !== Verdict.NoMatch) {
			result.verdict = Verdict.Unknown;
			result.reason = "provider_unavailable";
		}
	}
	return result;
}

export function urlDecision(verdict, enforce) {
	if (verdict === Verdict.Threat) return { delete: enforce, notify: true };
	if (verdict === Verdict.Unknown) return { delete: false, notify: true };
	return { delete: false, notify: false };
}

export function parseProviderDuration(value) {
	const match = /^(\d+(?:\.\d+)?)(s|m|h)$/u.exec(value);
	if (!match) return null;
	const multiplier = { s: 1000, m: 60_000, h: 3_600_000 }[match[2]];
	const milliseconds = Number(match[1]) * multiplier;
	return Number.isFinite(milliseconds) && milliseconds >= 0 ? milliseconds : null;
}


