import { defineConfig, mergeConfig } from 'vite';
import base from './vite.config.js';

// Used only by the Playwright webServer. Pre-bundles every dependency up front (the scan covers all
// source files, not just the entry) so Vite does not discover one mid-test and force a full page
// reload — a reload during the mocked server install marks the install failed (a source of flakiness).
export default defineConfig((env) =>
	mergeConfig(base(env), {
		optimizeDeps: {
			entries: ['src/**/*.svelte', 'src/**/*.ts', '!src/**/*.test.ts'],
			include: ['dexie', 'libsodium-wrappers']
		}
	})
);
