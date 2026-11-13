import { describe, expect, it } from 'vitest';
import { legacyPathSection, redirectTarget, sectionFromParam, settingsUrl } from '../../src/lib/state/settings-url';
import { SECTION_IDS, SECTIONS, isSectionId, sectionDef, sectionGroups } from '../../src/lib/components/settings/registry';
import { firstIncomplete, setupComplete, setupSteps } from '../../src/lib/state/setup';

describe('?settings= parsing', () => {
	it('is closed when the parameter is absent', () => {
		expect(sectionFromParam(null)).toBeNull();
		expect(sectionFromParam(undefined)).toBeNull();
	});
	it('accepts every known section', () => {
		for (const id of SECTION_IDS) expect(sectionFromParam(id)).toBe(id);
	});
	it('falls back to General for empty or unknown values', () => {
		expect(sectionFromParam('')).toBe('general');
		expect(sectionFromParam('nope')).toBe('general');
		expect(sectionFromParam('MODELS')).toBe('general');
		expect(sectionFromParam('__proto__')).toBe('general');
	});
});

describe('settingsUrl', () => {
	const at = (search: string, hash = '') => ({ pathname: '/chat/abc', search, hash });
	it('adds the parameter and keeps path, other params and hash', () => {
		expect(settingsUrl(at(''), 'servers')).toBe('/chat/abc?settings=servers');
		expect(settingsUrl(at('?a=1', '#x'), 'vault')).toBe('/chat/abc?a=1&settings=vault#x');
	});
	it('replaces an existing parameter', () => {
		expect(settingsUrl(at('?settings=models&connected=google'), 'connectors')).toBe(
			'/chat/abc?settings=connectors&connected=google'
		);
	});
	it('removes it again when closing', () => {
		expect(settingsUrl(at('?settings=models'), null)).toBe('/chat/abc');
		expect(settingsUrl(at('?settings=models&a=1'), null)).toBe('/chat/abc?a=1');
	});
	it('round-trips through the parser', () => {
		for (const id of SECTION_IDS) {
			const u = new URL(settingsUrl(at(''), id), 'http://x');
			expect(sectionFromParam(u.searchParams.get('settings'))).toBe(id);
		}
	});
});

describe('old /settings/* routes', () => {
	it('maps tabs to sections (env became the vault, account became General)', () => {
		expect(legacyPathSection('/settings/models')).toBe('models');
		expect(legacyPathSection('/settings/servers')).toBe('servers');
		expect(legacyPathSection('/settings/connectors')).toBe('connectors');
		expect(legacyPathSection('/settings/permissions')).toBe('permissions');
		expect(legacyPathSection('/settings/env')).toBe('vault');
		expect(legacyPathSection('/settings/account')).toBe('general');
		expect(legacyPathSection('/settings')).toBe('general');
		expect(legacyPathSection('/settings/')).toBe('general');
		expect(legacyPathSection('/settings/whatever')).toBe('general');
	});
	it('ignores other paths', () => {
		expect(legacyPathSection('/servers')).toBeNull();
		expect(legacyPathSection('/settingsfoo')).toBeNull();
		expect(legacyPathSection('/chat/settings')).toBeNull();
		expect(legacyPathSection('/settings/a/b')).toBeNull();
	});
	it('redirects into the chat page with other query params kept', () => {
		expect(redirectTarget({ search: '' }, 'models')).toBe('/chat?settings=models');
		expect(redirectTarget({ search: '?connected=google' }, 'connectors')).toBe('/chat?connected=google&settings=connectors');
		expect(redirectTarget({ search: '?error=access_denied' }, 'connectors')).toBe('/chat?error=access_denied&settings=connectors');
	});
});

describe('registry', () => {
	it('has a definition with a lazy loader for every id', () => {
		expect(SECTIONS.map((s) => s.id)).toEqual([...SECTION_IDS]);
		for (const s of SECTIONS) {
			expect(typeof s.load).toBe('function');
			expect(s.label.length).toBeGreaterThan(0);
		}
	});
	it('validates ids and falls back to the first section', () => {
		expect(isSectionId('vault')).toBe(true);
		expect(isSectionId('env')).toBe(false);
		expect(isSectionId(undefined)).toBe(false);
		expect(sectionDef('advanced').id).toBe('advanced');
	});
	it('groups every section exactly once', () => {
		const ids = sectionGroups().flatMap((g) => g.items.map((i) => i.id));
		expect(ids.sort()).toEqual([...SECTION_IDS].sort());
	});
});

describe('setup steps', () => {
	it('points each step at its section and picks the first incomplete one', () => {
		const steps = setupSteps({ key: false, server: false, agent: false });
		expect(steps.map((s) => s.section)).toEqual(['models', 'servers', 'general']);
		expect(firstIncomplete(steps)?.id).toBe('key');
		expect(firstIncomplete(setupSteps({ key: true, server: false, agent: false }))?.id).toBe('server');
	});
	it('the server is optional for completion', () => {
		expect(setupComplete(setupSteps({ key: true, server: false, agent: true }))).toBe(true);
		expect(setupComplete(setupSteps({ key: true, server: true, agent: false }))).toBe(false);
	});
});
