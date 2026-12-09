import assert from "node:assert/strict";
import test from "node:test";
import { extractLinks, inspectLinks, publicUrl, urlDecision, Verdict } from "./core.mjs";
import { isInternshipAd, SpamDetector, SpamReason, spamDecision } from "./spam.mjs";
import { GoogleSafeBrowsing } from "./safe-browsing.mjs";

test("extracts explicit links once and trims closing punctuation", () => {
	assert.deepEqual(extractLinks("see https://example.com/a). and https://example.com/a)."), [
		"https://example.com/a",
	]);
});

test("filters URL queries, fragments, private paths, and private hosts", () => {
	assert.equal(publicUrl("https://example.com/public"), true);
	assert.equal(publicUrl("https://example.com/path?"), false);
	assert.equal(publicUrl("https://example.com/path#"), false);
	assert.equal(publicUrl("https://example.com/share/abc"), false);
	assert.equal(publicUrl("https://docs.google.com/document/d/123"), false);
	assert.equal(publicUrl("https://127.0.0.1/admin"), false);
});

test("inspection does not send private URLs and rejects excessive URL counts", async () => {
	const checked = [];
	const privateResult = await inspectLinks("https://example.com/path?secret=x", async (url) => { checked.push(url); return Verdict.NoMatch; });
	assert.equal(privateResult.verdict, Verdict.Unknown);
	assert.equal(checked.length, 0);
	const crowded = Array.from({ length: 9 }, (_, index) => `https://site${index}.example.org/path`).join(" ");
	const crowdedResult = await inspectLinks(crowded, async (url) => { checked.push(url); return Verdict.NoMatch; });
	assert.deepEqual(crowdedResult, { verdict: Verdict.Unknown, count: 9, reason: "too_many_urls" });
	assert.equal(checked.length, 0);
});

test("applies URL moderation policies", () => {
	assert.deepEqual(urlDecision(Verdict.Threat, false), { delete: false, notify: true });
	assert.deepEqual(urlDecision(Verdict.Threat, true), { delete: true, notify: true });
	assert.deepEqual(urlDecision(Verdict.Unknown, true), { delete: false, notify: true });
});

test("Safe Browsing hashes cache keys and fails closed on stale threat results", async () => {
	const originalFetch = globalThis.fetch;
	let now = 1_000_000;
	let calls = 0;
	globalThis.fetch = async (input) => {
		calls++;
		const requestURL = new URL(input);
		assert.equal(requestURL.searchParams.get("key"), "test-api-key");
		assert.equal(requestURL.searchParams.get("urls"), "https://example.com/path");
		return new Response(JSON.stringify({ threats: [{ url: "https://example.com/path", threatTypes: ["MALWARE"] }], cacheDuration: "1h" }), { status: 200 });
	};
	try {
		const checker = new GoogleSafeBrowsing("test-api-key", () => now);
		assert.equal(await checker.check("https://example.com/path"), Verdict.Threat);
		assert.equal(await checker.check("https://example.com/path"), Verdict.Threat);
		assert.equal(calls, 1);
		now += 31 * 60_000;
		assert.equal(await checker.check("https://example.com/path"), Verdict.Unknown);
		assert.equal(calls, 1);
	} finally {
		globalThis.fetch = originalFetch;
	}
});

test("internship detection requires both the topic and recruiting language", () => {
	assert.equal(isInternshipAd("インターン募集！応募はこちら"), true);
	assert.equal(isInternshipAd("Internship applications are open"), true);
	assert.equal(isInternshipAd("インターンの思い出を話そう"), false);
	assert.equal(isInternshipAd("アルバイト募集"), false);
	assert.deepEqual(spamDecision({ reason: SpamReason.InternshipAd, count: 1, alert: true }, false, true), { delete: true, notify: true });
});

test("counts distinct messages for burst and repeated URL rules", async () => {
	let now = 1_000_000;
	const burst = new SpamDetector(() => now);
	for (let index = 0; index < 5; index++) {
		const result = await burst.observe("user", `burst-${index}`, `different ${index}`);
		assert.equal(result.reason, undefined);
	}
	const sixth = await burst.observe("user", "burst-5", "different 5");
	assert.equal(sixth.reason, SpamReason.Burst);
	assert.equal(sixth.count, 6);
	assert.equal(sixth.alert, true);
	assert.deepEqual(await burst.observe("user", "burst-5", "different 5"), { duplicate: true });

	now = 2_000_000;
	const repeatedURL = new SpamDetector(() => now);
	for (let index = 0; index < 3; index++) {
		await repeatedURL.observe("other", `url-${index}`, `event ${index} https://example.com/event`);
		now += 6_000;
	}
	const fourth = await repeatedURL.observe("other", "url-3", "event 3 https://example.com/event");
	assert.equal(fourth.reason, SpamReason.RepeatURL);
	assert.equal(fourth.count, 4);
});

