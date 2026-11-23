import { afterEach, describe, expect, it } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import ItemList from '$lib/components/vault/ItemList.svelte';
import ItemModal from '$lib/components/vault/ItemModal.svelte';
import { vault } from '$lib/vault/vault.svelte';
import { app } from '$lib/state/app.svelte';
import type { VaultItem } from '$lib/vault/items';

const login = (id: string, label: string, host: string, username: string, extra: Record<string, unknown> = {}): VaultItem =>
	({
		id, type: 'login', version: 1, wrapped_ik: '', label, created_at: 1700000000, updated_at: 1700000000,
		payload: { v: 1, label, url: `https://${host}`, origins: [`https://${host}`], username, password: 'pw-' + id, scope: 'all', ...extra }
	}) as unknown as VaultItem;

let comp: ReturnType<typeof mount> | undefined;
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
	vault.items = [];
});

describe('vault ItemList grouping', () => {
	it('groups sites with 2+ logins and shows usernames', () => {
		vault.items = [login('a', 'ex one', 'example.com', 'a@x.com'), login('b', 'ex two', 'example.com', 'b@x.com'), login('c', 'solo', 'other.org', 'solo@x.com')];
		comp = mount(ItemList, { target: document.body, props: { type: 'login', empty: 'none' } });
		flushSync();
		const header = document.querySelector('[data-testid="vault-site-example.com"]');
		expect(header?.textContent).toContain('example.com');
		expect(header?.textContent).toContain('2 accounts');
		expect(document.querySelector('[data-testid="vault-site-other.org"]')).toBeNull();
		expect(document.body.textContent).toContain('a@x.com');
		expect(document.body.textContent).toContain('solo@x.com');
		expect(document.querySelector('[aria-label="Add another account on example.com"]')).not.toBeNull();
	});

	it('shows the agent badge and server name', () => {
		app.nodes = [{ id: 'n1', name: 'Berlin box' }] as never;
		vault.items = [login('a', 'gh', 'github.com', 'bot@x.com', { source: 'agent', source_node: 'n1', notes: 'for releases' })];
		comp = mount(ItemList, { target: document.body, props: { type: 'login', empty: 'none' } });
		flushSync();
		expect(document.querySelector('[data-testid="agent-badge"]')).not.toBeNull();
		expect(document.body.textContent).toContain('Created by Berlin box');
		app.nodes = [];
	});
});

describe('vault ItemModal login view', () => {
	it('shows website link, created-by, notes and collapsed previous passwords', () => {
		app.nodes = [];
		const item = login('a', 'gh', 'github.com', 'bot@x.com', { source: 'agent', source_node: 'gone', notes: 'for releases', previous_passwords: [{ password: 'old1', replaced_at: 1 }] });
		comp = mount(ItemModal, { target: document.body, props: { type: 'login', existing: item, onclose: () => {} } });
		flushSync();
		const a = document.querySelector('[data-testid="login-details"] a') as HTMLAnchorElement;
		expect(a.href).toBe('https://github.com/');
		expect(a.rel).toContain('noopener');
		expect(document.querySelector('[data-testid="created-by"]')?.textContent).toContain('one of your servers');
		expect(document.querySelector('[data-testid="agent-notes"]')?.textContent).toBe('for releases');
		const prev = document.querySelector('[data-testid="previous-passwords"]') as HTMLDetailsElement;
		expect(prev.open).toBe(false);
	});

	it('Add another account opens an empty form with the website filled', () => {
		const item = login('a', 'gh', 'github.com', 'bot@x.com');
		comp = mount(ItemModal, { target: document.body, props: { type: 'login', existing: item, onclose: () => {} } });
		flushSync();
		(Array.from(document.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Add another account') as HTMLButtonElement).click();
		flushSync();
		const inputs = Array.from(document.querySelectorAll('input')) as HTMLInputElement[];
		expect(inputs.some((i) => i.value === 'https://github.com')).toBe(true);
		expect(inputs.some((i) => i.value === 'bot@x.com')).toBe(false);
		expect(document.body.textContent).toContain('Add website login');
	});

	it('prefill opens a new login with the site', () => {
		comp = mount(ItemModal, { target: document.body, props: { type: 'login', prefill: { url: 'https://example.com' }, onclose: () => {} } });
		flushSync();
		expect((Array.from(document.querySelectorAll('input')) as HTMLInputElement[]).some((i) => i.value === 'https://example.com')).toBe(true);
	});
});
