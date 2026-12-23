import type { BotRuntime } from "./index";

export interface Env {
	BOT: DurableObjectNamespace<BotRuntime>;
	DISCORD_TOKEN: string;
	GOOGLE_API_KEY: string;
	DISCORD_GUILD_ID: string;
	DISCORD_CHANNEL_IDS: string;
	DISCORD_LOG_CHANNEL_ID: string;
	ACK_URL_SHARING: string;
	ENFORCE?: string;
	SPAM_ENFORCE?: string;
	SPAM_CHANNEL_IDS?: string;
	COMMUNITY_SHARE_ENABLED?: string;
	ACK_COMMUNITY_SHARING?: string;
	COMMUNITY_SHARE_URL?: string;
	COMMUNITY_SHARE_TOKEN?: string;
	COMMUNITY_SHARE_CHANNEL_IDS?: string;
}

export interface Config {
	token: string;
	googleApiKey: string;
	guildId: string;
	channels: Set<string>;
	spamChannels: Set<string>;
	logChannel: string;
	enforce: boolean;
	spamEnforce: boolean;
	communityShareEnabled: boolean;
	shareUrl: string;
	shareToken: string;
	shareChannels: Set<string>;
}

const snowflake = /^\d{17,22}$/;
const shareToken = /^[A-Za-z0-9_-]{43,128}$/;

function required(value: string | undefined): string {
	const result = value?.trim() ?? "";
	if (!result) throw new Error("required configuration is missing");
	return result;
}

function ids(value: string | undefined, name: string): Set<string> {
	const result = new Set((value ?? "").split(",").map((id) => id.trim()).filter(Boolean));
	if (!result.size || [...result].some((id) => !snowflake.test(id))) {
		throw new Error(`invalid ${name} configuration`);
	}
	return result;
}

export function loadConfig(env: Env): Config {
	const token = required(env.DISCORD_TOKEN);
	const googleApiKey = required(env.GOOGLE_API_KEY);
	const guildId = required(env.DISCORD_GUILD_ID);
	const logChannel = required(env.DISCORD_LOG_CHANNEL_ID);
	if (!snowflake.test(guildId) || !snowflake.test(logChannel) || env.ACK_URL_SHARING !== "true") {
		throw new Error("required configuration or URL sharing acknowledgement is invalid");
	}
	const channels = ids(env.DISCORD_CHANNEL_IDS, "monitored channel IDs");
	const spamChannels = env.SPAM_CHANNEL_IDS?.trim()
		? ids(env.SPAM_CHANNEL_IDS, "spam channel IDs")
		: new Set(channels);
	if (channels.has(logChannel) || spamChannels.has(logChannel)) {
		throw new Error("log channel cannot be monitored");
	}

	const communityShareEnabled = env.COMMUNITY_SHARE_ENABLED === "true";
	let shareUrl = "";
	let shareTokenValue = "";
	let shareChannels = new Set<string>();
	if (communityShareEnabled) {
		if (env.ACK_COMMUNITY_SHARING !== "true") {
			throw new Error("community sharing acknowledgement is required");
		}
		shareUrl = required(env.COMMUNITY_SHARE_URL);
		shareTokenValue = required(env.COMMUNITY_SHARE_TOKEN);
		shareChannels = ids(env.COMMUNITY_SHARE_CHANNEL_IDS, "community share channel IDs");
		let endpoint: URL;
		try {
			endpoint = new URL(shareUrl);
		} catch {
			throw new Error("invalid community share endpoint");
		}
		if (
			endpoint.protocol !== "https:" ||
			!endpoint.hostname ||
			endpoint.username ||
			endpoint.password ||
			endpoint.pathname !== "/share" ||
			endpoint.search ||
			endpoint.hash ||
			!shareToken.test(shareTokenValue)
		) {
			throw new Error("invalid community share credentials");
		}
		for (const channel of shareChannels) {
			if (!channels.has(channel) || channel === logChannel) {
				throw new Error("community share channels must be monitored channels");
			}
		}
	}

	return {
		token,
		googleApiKey,
		guildId,
		channels,
		spamChannels,
		logChannel,
		enforce: env.ENFORCE === "true",
		spamEnforce: env.SPAM_ENFORCE === "true",
		communityShareEnabled,
		shareUrl,
		shareToken: shareTokenValue,
		shareChannels,
	};
}

