import { defineConfig, mergeConfig } from 'vite';
import base from './vite.config.js';

// Used only by the Playwright webServer. Pre-bundles the lazily imported deps so Vite
// does not discover them mid-test and force a full page reload (a source of flakiness).
export default defineConfig((env) =>
	mergeConfig(base(env), {
		optimizeDeps: { include: ['dexie', 'libsodium-wrappers'] }
	})
);
