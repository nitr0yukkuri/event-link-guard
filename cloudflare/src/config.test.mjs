import test from "node:test";
import assert from "node:assert/strict";
import { loadConfig } from "./config.mjs";

const valid = {
	DISCORD_TOKEN: "bot-token",
	GOOGLE_API_KEY: "google-key",
	DISCORD_GUILD_ID: "123",
	DISCORD_CHANNEL_IDS: "789",
	DISCORD_LOG_CHANNEL_ID: "456",
	ACK_URL_SHARING: "true",
};

test("URL scanning stays enabled by default and internship deletion defaults on", () => {
	const config = loadConfig(valid);
	assert.equal(config.urlScan, true);
	assert.equal(config.enforceInternshipAd, true);
	assert.deepEqual([...config.urlChannels], ["789"]);
});

test("internship-only mode needs no Google key or URL-sharing acknowledgement", () => {
	const config = loadConfig({
		DISCORD_TOKEN: "bot-token",
		DISCORD_GUILD_ID: "123",
		DISCORD_LOG_CHANNEL_ID: "456",
		SPAM_CHANNEL_IDS: "789",
		URL_SCAN: "false",
		ACK_URL_SHARING: "false",
	});
	assert.equal(config.urlScan, false);
	assert.equal(config.googleKey, "");
	assert.equal(config.urlChannels.size, 0);
	assert.deepEqual([...config.spamChannels], ["789"]);
	assert.equal(config.enforceInternshipAd, true);
});

test("URL scanning still requires its privacy acknowledgement and API key", () => {
	assert.throws(() => loadConfig({ ...valid, ACK_URL_SHARING: "false" }), /ACK_URL_SHARING/u);
	assert.throws(() => loadConfig({ ...valid, GOOGLE_API_KEY: "" }), /missing credentials/u);
});

test("internship-only mode still requires an explicit moderation channel", () => {
	assert.throws(() => loadConfig({
		DISCORD_TOKEN: "bot-token",
		DISCORD_GUILD_ID: "123",
		DISCORD_LOG_CHANNEL_ID: "456",
		URL_SCAN: "false",
	}), /empty channel list/u);
});
