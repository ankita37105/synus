import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';

// Unit tests (tests/unit, plus *.test.ts beside the code in src/). E2E lives in tests/e2e and runs under Playwright.
export default defineConfig({
	plugins: [sveltekit()],
	resolve: { conditions: ['browser'] },
	test: {
		environment: 'jsdom',
		include: ['tests/unit/**/*.test.ts', 'src/**/*.test.ts'],
		setupFiles: ['tests/unit/setup.ts'],
		restoreMocks: true
	}
});
