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

export function loadConfig(env) {
	const token = env.DISCORD_TOKEN || "";
	const googleKey = env.GOOGLE_API_KEY || "";
	const guildId = (env.DISCORD_GUILD_ID || "").trim();
	const logChannelId = (env.DISCORD_LOG_CHANNEL_ID || "").trim();
	const urlScan = parseBoolean(env, "URL_SCAN", true);
	const configuredURLChannels = parseChannels(env.DISCORD_CHANNEL_IDS || "");
	const urlChannels = urlScan ? configuredURLChannels : new Set();
	const spamChannels = (env.SPAM_CHANNEL_IDS || "").trim()
		? parseChannels(env.SPAM_CHANNEL_IDS)
		: new Set(configuredURLChannels);
	if (!token || (urlScan && !googleKey) || !validId(guildId) || !validId(logChannelId)) throw new Error("missing credentials or invalid Discord IDs");
	const channelGroups = [spamChannels];
	if (urlScan) channelGroups.push(urlChannels);
	for (const channels of channelGroups) {
		if (!channels.size || channels.has(logChannelId)) throw new Error("empty channel list or monitored log channel");
	}
	if (urlScan && parseBoolean(env, "ACK_URL_SHARING", false) !== true) throw new Error("review privacy notice and set ACK_URL_SHARING=true before starting");
	return {
		token,
		googleKey,
		guildId,
		logChannelId,
		urlScan,
		urlChannels,
		spamChannels,
		enforceURL: parseBoolean(env, "ENFORCE", false),
		enforceSpam: parseBoolean(env, "SPAM_ENFORCE", false),
		enforceInternshipAd: parseBoolean(env, "INTERNSHIP_AD_ENFORCE", false),
	};
}
