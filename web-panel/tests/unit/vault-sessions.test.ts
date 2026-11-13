// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { loadSodium } from '$lib/vault/sodium';
import { originHash } from '$lib/vault/crypto';
import { buildSiteIndex, groupSessions, refreshErrorText, retryText, worstStatus } from '$lib/vault/sessions';
import { parseCancelParams, stripCancelParams } from '$lib/vault/recovery-link';
import { redirectTarget } from '$lib/state/settings-url';
import type { VaultItem } from '$lib/vault/items';
import type { PvSessionHealth } from '$lib/api/pvault';

await loadSodium();

const item = (id: string, type: 'login' | 'session', label: string, payload: Record<string, unknown>): VaultItem => ({
	id,
	type,
	version: 1,
	payload: { v: 1, label, ...payload } as never,
	wrapped_ik: '',
	label,
	created_at: 0,
	updated_at: 0
});
const row = (blind: string, node: string, status: PvSessionHealth['status'], state: PvSessionHealth['refresh']['state'] = 'none'): PvSessionHealth => ({
	blind_site: blind,
	node_id: `n_${node}`,
	node_name: node,
	status,
	captured_at: 1,
	refresh: { state }
});

describe('originHash', () => {
	it('matches SHA-256("pv1|site|https://shop.example") base64url', () => {
		expect(originHash('https://shop.example')).toBe('VDANq9GkOwPUROItU4zN6wkzDHmoEAjsZohxbbPi0UQ');
	});
	it('normalises the origin first', () => {
		expect(originHash('https://Shop.Example:443/login?x=1')).toBe(originHash('https://shop.example'));
	});
});

describe('sessions grouping', () => {
	const shop = originHash('https://shop.example');
	const other = originHash('https://other.example');
	const login = item('l1', 'login', 'Shop', { origins: ['https://shop.example', 'https://alt.example'], password: 'pw' });
	const nopw = item('l2', 'login', 'NoPw', { origins: ['https://nopw.example'], password: '' });
	const sess = item('s1', 'session', 'Shop session', { origin: 'https://shop.example' });

	it('indexes every origin of a login plus session items', () => {
		const idx = buildSiteIndex([login, sess]);
		expect(idx.get(originHash('https://alt.example'))?.login?.id).toBe('l1');
		expect(idx.get(shop)?.sessionItems.map((i) => i.id)).toEqual(['s1']);
	});
	it('groups servers per site, names known sites, and flags unknown ones', () => {
		const g = groupSessions([row(shop, 'vps-2', 'fresh'), row(shop, 'vps-1', 'expired', 'running'), row(other, 'vps-1', 'fresh')], [login, sess]);
		expect(g).toHaveLength(2);
		expect(g[0]).toMatchObject({ name: 'Shop', known: true, worst: 'expired', refreshing: true, canRefresh: true, origin: 'https://shop.example' });
		expect(g[0]!.servers.map((s) => s.node_name)).toEqual(['vps-1', 'vps-2']);
		expect(g[1]).toMatchObject({ name: 'Unknown site (saved on vps-1)', known: false, canRefresh: false, origin: null });
	});
	it('cannot refresh without a password', () => {
		const g = groupSessions([row(originHash('https://nopw.example'), 'a', 'fresh')], [nopw]);
		expect(g[0]!.canRefresh).toBe(false);
	});
	it('worst status ranks expired > expiring > fresh', () => {
		expect(worstStatus([{ status: 'fresh' }, { status: 'expiring' }])).toBe('expiring');
		expect(worstStatus([{ status: 'expiring' }, { status: 'expired' }, { status: 'fresh' }])).toBe('expired');
		expect(worstStatus([])).toBe('fresh');
	});
});

describe('retry text and refresh errors', () => {
	it('words seconds as minutes or hours', () => {
		expect(retryText(30)).toBe('a minute');
		expect(retryText(1800)).toBe('about 30 minutes');
		expect(retryText(3600)).toBe('about 1 hour');
		expect(retryText(7300)).toBe('about 2 hours');
		expect(retryText(undefined)).toBe('a little while');
	});
	it('maps hub error codes to friendly text', () => {
		expect(refreshErrorText({ status: 429, code: 'refresh_rate_limited', data: { retry_after_s: 7200 } })).toContain('about 2 hours');
		expect(refreshErrorText({ status: 409, code: 'site_busy' })).toContain('right now');
		expect(refreshErrorText({ status: 409, code: 'no_session_node' })).toContain('None of your servers');
		expect(refreshErrorText({ status: 409, code: 'node_offline' })).toContain('offline');
		expect(refreshErrorText({ status: 500, message: 'boom' })).toBe('boom');
	});
});

describe('cancel recovery link', () => {
	it('parses id and token only when both exist', () => {
		expect(parseCancelParams('?settings=vault&cancel_recovery=r1&token=a.b')).toEqual({ id: 'r1', token: 'a.b' });
		expect(parseCancelParams('?cancel_recovery=r1')).toBeNull();
		expect(parseCancelParams('?token=a.b')).toBeNull();
		expect(parseCancelParams('')).toBeNull();
	});
	it('strips only those params and keeps path, others and hash', () => {
		expect(stripCancelParams('/chat?settings=vault&cancel_recovery=r1&token=a.b&x=1#h')).toBe('/chat?settings=vault&x=1#h');
		expect(stripCancelParams('/chat?cancel_recovery=r1&token=a.b')).toBe('/chat');
	});
	it('the /settings/vault redirect keeps the params', () => {
		const t = redirectTarget({ search: '?cancel_recovery=r1&token=a.b' }, 'vault');
		expect(parseCancelParams(t.slice(t.indexOf('?')))).toEqual({ id: 'r1', token: 'a.b' });
		expect(t.startsWith('/chat?')).toBe(true);
		expect(t).toContain('settings=vault');
	});
});
