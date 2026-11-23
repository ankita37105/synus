import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import { pvault } from '$lib/api/pvault';
import InboxWaitingBanner from '$lib/components/vault/InboxWaitingBanner.svelte';

const rows = (n: number) => Array.from({ length: n }, (_, i) => ({ id: `i${i}`, node_id: 'n1', sealed: 'x' }));
let comp: ReturnType<typeof mount> | undefined;

async function show() {
	comp = mount(InboxWaitingBanner, { target: document.body });
	await new Promise((r) => setTimeout(r, 0));
	flushSync();
	return document.querySelector('[data-testid="vault-inbox-waiting"]');
}

beforeEach(() => vi.restoreAllMocks());
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
});

describe('InboxWaitingBanner', () => {
	it('is hidden with 0 rows', async () => {
		vi.spyOn(pvault, 'inbox').mockResolvedValue(rows(0));
		expect(await show()).toBeNull();
	});
	it('shows the count for 2 rows', async () => {
		vi.spyOn(pvault, 'inbox').mockResolvedValue(rows(2));
		const el = await show();
		expect(el?.textContent).toContain('2 new items from your servers are waiting');
		expect(el?.textContent).toContain('Unlock your vault');
	});
	it('uses the singular for 1 row', async () => {
		vi.spyOn(pvault, 'inbox').mockResolvedValue(rows(1));
		expect((await show())?.textContent).toContain('1 new item from your servers is waiting');
	});
	it('is hidden on error', async () => {
		vi.spyOn(pvault, 'inbox').mockRejectedValue(new Error('boom'));
		expect(await show()).toBeNull();
	});
});
