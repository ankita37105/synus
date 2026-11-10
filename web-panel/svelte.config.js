import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

/**
 * Static build so the whole panel can be embedded into the nx-hub Go binary
 * via go:embed and served as one container. SPA fallback keeps client-side
 * routing (e.g. /dashboard/chat) working from a single index.html.
 * @type {import('@sveltejs/kit').Config}
 */
const config = {
	preprocess: vitePreprocess(),
	kit: {
		adapter: adapter({
			pages: 'build',
			assets: 'build',
			fallback: 'index.html',
			precompress: false,
			strict: false
		}),
		// The panel is an authenticated SPA talking to nx-hub over HTTP/WSS,
		// so nothing is prerendered at build time; index.html boots the app.
		prerender: { entries: [] }
	}
};

export default config;
