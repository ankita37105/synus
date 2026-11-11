// @vitest-environment node
// Static guard: the web app must never read or write a session token in JS-accessible storage,
// and must not send bearer auth. Auth is the HttpOnly cookie plus the X-Synus-CSRF header.
import fs from 'node:fs';
import path from 'node:path';
import { describe, it, expect } from 'vitest';

const root = path.resolve(__dirname, '../../src');
function walk(dir: string): string[] {
	return fs.readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
		const p = path.join(dir, e.name);
		return e.isDirectory() ? walk(p) : /\.(ts|svelte)$/.test(e.name) ? [p] : [];
	});
}
const files = walk(root);

describe('no session token handling in the browser app', () => {
	it('has no tokenStore / synus.session key / Authorization header outside the mock hub', () => {
		for (const f of files) {
			if (f.endsWith(path.join('api', 'mock.ts'))) continue; // the mock plays the hub
			const src = fs.readFileSync(f, 'utf8');
			expect(src, f).not.toMatch(/tokenStore/);
			expect(src, f).not.toMatch(/synus\.session/);
			expect(src, f).not.toMatch(/Authorization/);
			expect(src, f).not.toMatch(/searchParams\.set\(['"]token['"]/);
		}
	});
	it('every localStorage key used by the app is a non-secret preference', () => {
		const keys = new Set<string>();
		for (const f of files) {
			if (f.endsWith(path.join('api', 'mock.ts'))) continue;
			const src = fs.readFileSync(f, 'utf8');
			for (const m of src.matchAll(/['"`](synus\.[\w.]+)['"`]/g)) keys.add(m[1]!);
		}
		expect(keys.size).toBeGreaterThan(0);
		for (const k of keys) expect(k, k).not.toMatch(/token|session|secret|password/i);
	});
});
