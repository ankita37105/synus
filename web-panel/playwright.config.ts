import { defineConfig } from '@playwright/test';
import net from 'node:net';

// Find a free port once in the main process; workers re-evaluate this file, so the
// choice is shared through the environment.
async function freePort(): Promise<number> {
	return new Promise((resolve, reject) => {
		const srv = net.createServer();
		srv.unref();
		srv.on('error', reject);
		srv.listen(0, '127.0.0.1', () => {
			const { port } = srv.address() as net.AddressInfo;
			srv.close(() => resolve(port));
		});
	});
}
if (!process.env.SYNUS_E2E_PORT) process.env.SYNUS_E2E_PORT = String(await freePort());
const port = Number(process.env.SYNUS_E2E_PORT);
const baseURL = `http://127.0.0.1:${port}`;

// Browser: bundled Chromium by default. Set E2E_CHANNEL=chrome|msedge to use an installed
// browser when Playwright's own download is unavailable.
const channel = process.env.E2E_CHANNEL || undefined;

export const AUTH_STATE = 'tests/e2e/.auth/state.json';

export default defineConfig({
	testDir: 'tests/e2e',
	outputDir: 'test-results',
	timeout: 90_000,
	expect: { timeout: 20_000 },
	fullyParallel: false,
	workers: 1,
	retries: process.env.CI ? 1 : 0,
	reporter: [['list'], ['html', { open: 'never', outputFolder: 'playwright-report' }]],
	use: {
		baseURL,
		...(channel ? { channel } : {}),
		// First visits follow the OS theme; pin dark so specs keep their dark baseline.
		colorScheme: 'dark',
		trace: 'retain-on-failure',
		screenshot: 'only-on-failure'
	},
	projects: [
		// Signs up + onboards once (it is itself the onboarding test) and saves the session.
		// Loads the app once so the first real spec does not pay for a cold Vite compile.
		{ name: 'warmup', testMatch: /00-warmup\.setup\.ts/ },
		{ name: 'onboarding', testMatch: /01-onboarding\.spec\.ts/, dependencies: ['warmup'] },
		{
			name: 'app',
			testMatch: /(?!01-)\d\d-.*\.spec\.ts/,
			testIgnore: /01-onboarding\.spec\.ts/,
			dependencies: ['onboarding'],
			use: { storageState: AUTH_STATE }
		}
	],
	webServer: {
		command: `npx vite dev --config vite.e2e.config.js --mode mock --host 127.0.0.1 --port ${port} --strictPort`,
		url: baseURL,
		reuseExistingServer: false,
		timeout: Number(process.env.E2E_SERVER_TIMEOUT) || 120_000,
		stdout: 'ignore',
		stderr: 'pipe'
	}
});
