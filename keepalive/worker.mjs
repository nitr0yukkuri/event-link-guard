export default {
	async scheduled(_controller, env) {
		const target = new URL(env.RENDER_HEALTH_URL);
		if (target.protocol !== "https:" || !target.pathname.endsWith("/healthz")) {
			throw new Error("RENDER_HEALTH_URL must be the Render HTTPS /healthz URL");
		}

		const response = await fetch(target, {
			method: "GET",
			signal: AbortSignal.timeout(10_000),
		});
		if (!response.ok) {
			throw new Error(`Render health check returned HTTP ${response.status}`);
		}
	},
};
