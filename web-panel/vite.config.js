import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig, loadEnv, searchForWorkspaceRoot } from 'vite';

// Dev proxy: the panel talks to the Synus hub (default :8642). In mock mode
// (`npm run dev:mock`) the API and event stream are simulated in the browser.
// Override with SYNUS_HUB=http://host:port in web-panel/.env.
export default defineConfig(({ mode }) => {
	const hub = loadEnv(mode, '.', '').SYNUS_HUB || 'http://localhost:8642';
	return {
		plugins: [sveltekit()],
		// The vault's Argon2 worker lazy-loads libsodium (code splitting), which
		// the default "iife" worker format cannot bundle.
		worker: { format: 'es' },
		server: {
			port: 5173,
			// mock mode reads the repo's connectors-catalog/catalog.json (outside this folder)
			fs: { allow: [searchForWorkspaceRoot(process.cwd()), '../connectors-catalog'] },
			proxy: {
				'/api': { target: hub, changeOrigin: true, ws: true },
				'/install.sh': { target: hub, changeOrigin: true }
			}
		}
	};
});
