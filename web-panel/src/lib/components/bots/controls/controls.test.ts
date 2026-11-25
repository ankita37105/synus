// BotConnectorAccess (optimistic + rollback), BotReviewed (rows, Bypass marker, paging) and
// BotSettingsPanel (rules go to the rules endpoint, the rest to onsave).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import BotConnectorAccess from './BotConnectorAccess.svelte';
import BotReviewed from './BotReviewed.svelte';
import BotSettingsPanel, { otherFieldsChanged, rulesOf, sameRules, withRules } from './BotSettingsPanel.svelte';
import { toast } from '$lib/state/toast.svelte';
import type { BotDetail } from '$lib/bots/types';
import type { BotConnector, BotReview } from '$lib/api/types';

let comps: ReturnType<typeof mount>[] = [];
beforeEach(() => {
	if (!Element.prototype.animate)
		Element.prototype.animate = function () {
			const a = { cancel() {}, finish() {}, onfinish: null as null | (() => void), play() {}, pause() {}, currentTime: 0 };
			setTimeout(() => a.onfinish?.(), 0);
			return a as unknown as Animation;
		};
});
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
	toast.items = [];
});
function show(C: any, props: Record<string, unknown>) {
	comps.push(mount(C, { target: document.body, props }));
	flushSync();
}
const settle = async () => {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		await tick();
	}
};
const q = (sel: string) => document.querySelector<HTMLElement>(sel);
const qa = (sel: string) => Array.from(document.querySelectorAll<HTMLElement>(sel));

const conn = (id: string, access: BotConnector['access']): BotConnector => ({ connector_id: id, name: id.toUpperCase(), type: 't', access });

describe('BotConnectorAccess', () => {
	it('shows each connector and marks the current access', async () => {
		show(BotConnectorAccess, { botId: 'b', load: async () => [conn('gmail', 'read'), conn('github', 'off')] });
		await settle();
		const rows = qa('[data-testid="bot-connector-row"]');
		expect(rows.map((r) => r.dataset.access)).toEqual(['read', 'off']);
		expect(rows[0]!.querySelector('[data-testid="bot-connector-read"]')!.getAttribute('aria-pressed')).toBe('true');
	});
	it('changes at once and sends the new access', async () => {
		const save = vi.fn(async () => {});
		show(BotConnectorAccess, { botId: 'b', load: async () => [conn('gmail', 'read')], save });
		await settle();
		q('[data-testid="bot-connector-write"]')!.click();
		flushSync();
		expect(q('[data-testid="bot-connector-row"]')!.dataset.access).toBe('write');
		expect(save).toHaveBeenCalledWith('b', 'gmail', 'write');
	});
	it('rolls back and toasts when the hub says no', async () => {
		const save = vi.fn(async () => {
			throw new Error('Could not save the connector access.');
		});
		show(BotConnectorAccess, { botId: 'b', load: async () => [conn('gmail', 'read')], save });
		await settle();
		q('[data-testid="bot-connector-off"]')!.click();
		flushSync();
		expect(q('[data-testid="bot-connector-row"]')!.dataset.access).toBe('off');
		await settle();
		expect(q('[data-testid="bot-connector-row"]')!.dataset.access).toBe('read');
		expect(toast.items.at(-1)?.text).toContain('Could not save');
	});
	it('empty state links to Settings Connectors', async () => {
		show(BotConnectorAccess, { botId: 'b', load: async () => [] });
		await settle();
		const a = q('[data-testid="bot-connectors-empty"] a') as HTMLAnchorElement;
		expect(a.getAttribute('href')).toBe('/settings/connectors');
	});
});

const review = (i: number, over: Partial<BotReview> = {}): BotReview => ({
	id: `r${i}`,
	tool: 'bash',
	summary: `step ${i}`,
	verdict: 'approve',
	source: 'cache',
	reason: 'Same as before.',
	bypass: false,
	where: 'node',
	created_at: 1_000_000 - i,
	...over
});

describe('BotReviewed', () => {
	it('says "Nothing reviewed yet" when empty', async () => {
		show(BotReviewed, { botId: 'b', load: async () => [] });
		await settle();
		expect(q('[data-testid="bot-reviewed-empty"]')!.textContent).toContain('Nothing reviewed yet');
	});
	it('shows verdict, plain source and the Bypass marker', async () => {
		show(BotReviewed, {
			botId: 'b',
			load: async () => [review(1, { verdict: 'deny', source: 'block_list', bypass: true, reason: 'On your block list.' }), review(2, { verdict: 'escalate', source: 'reviewer', model: 'gpt-x' })]
		});
		await settle();
		const rows = qa('[data-testid="bot-review-row"]');
		expect(rows).toHaveLength(2);
		expect(rows[0]!.querySelector('[data-testid="bot-review-verdict"]')!.textContent).toBe('Blocked');
		expect(rows[0]!.querySelector('[data-testid="bot-review-bypass"]')).not.toBeNull();
		expect(rows[0]!.textContent).toContain('Decided by your block list');
		expect(rows[1]!.querySelector('[data-testid="bot-review-bypass"]')).toBeNull();
		expect(rows[1]!.querySelector('[data-testid="bot-review-verdict"]')!.textContent).toBe('Asked you');
		expect(rows[1]!.textContent).toContain('the reviewer (gpt-x)');
	});
	it('loads more with the before cursor of the last row', async () => {
		const load = vi.fn(async (_id: string, o: { before?: number; limit: number }) => (o.before ? [review(3)] : [review(1), review(2)]));
		show(BotReviewed, { botId: 'b', pageSize: 2, load });
		await settle();
		expect(qa('[data-testid="bot-review-row"]')).toHaveLength(2);
		const more = Array.from(document.querySelectorAll('button')).find((b) => b.textContent?.includes('Load more'))!;
		more.click();
		await settle();
		expect(load).toHaveBeenLastCalledWith('b', { before: 1_000_000 - 2, limit: 2 });
		expect(qa('[data-testid="bot-review-row"]')).toHaveLength(3);
		// a short last page hides the button
		expect(Array.from(document.querySelectorAll('button')).some((b) => b.textContent?.includes('Load more'))).toBe(false);
	});
});

const bot = (over: Partial<BotDetail> = {}): BotDetail => ({
	id: 'b1',
	name: 'Atlas',
	look: { shape: 'orb', color: 6 },
	status: 'idle',
	instructions: 'Own the notes.',
	notify: true,
	memoryPolicy: 'shared+private',
	reviewer: 'off',
	...over
});

describe('BotSettingsPanel helpers', () => {
	it('lays rules over the bot and compares them', () => {
		const m = withRules(bot(), { rules: 'r', allow: ['a'], block: ['b'], reviewer: 'strict' });
		expect(rulesOf(m)).toEqual({ rules: 'r', allow: ['a'], block: ['b'], reviewer: 'strict' });
		expect(sameRules(rulesOf(m), rulesOf(m))).toBe(true);
		expect(sameRules(rulesOf(m), { ...rulesOf(m), reviewer: 'off' })).toBe(false);
		expect(otherFieldsChanged(m, { ...m, rules: 'changed', reviewer: 'off' })).toBe(false);
		expect(otherFieldsChanged(m, { ...m, name: 'New' })).toBe(true);
	});
});

describe('BotSettingsPanel', () => {
	const stored = { rules: 'Ask first.', allow: ['github.com'], block: [], reviewer: 'review' as const };
	function setup(extra: Record<string, unknown> = {}) {
		const saveRules = vi.fn(async (_id: string, r: typeof stored) => r);
		const onsave = vi.fn();
		show(BotSettingsPanel, { bot: bot(), loadRules: async () => stored, saveRules, onsave, showConnectors: false, showReviewed: false, ...extra });
		return { saveRules, onsave };
	}
	const edit = (sel: string, value: string) => {
		const el = q(sel) as HTMLInputElement | HTMLTextAreaElement;
		el.value = value;
		el.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
	};
	const submit = async () => {
		(q('[data-testid="bot-save-bar"] button[type="submit"]') as HTMLButtonElement).click();
		await settle();
	};
	it('shows the rules from the hub', async () => {
		setup();
		await settle();
		expect((q('[data-testid="bot-rules"] textarea') as HTMLTextAreaElement).value).toBe('Ask first.');
		const pressed = qa('[data-testid="bot-reviewer"] button').find((b) => b.getAttribute('aria-pressed') === 'true');
		expect(pressed?.textContent?.trim()).toBe('Review');
	});
	it('saving an edited rule PUTs the rules and does not call onsave', async () => {
		const { saveRules, onsave } = setup();
		await settle();
		edit('[data-testid="bot-rules"] textarea', 'Never email outsiders.');
		await submit();
		expect(saveRules).toHaveBeenCalledTimes(1);
		expect(saveRules.mock.calls[0]![1]).toEqual({ ...stored, rules: 'Never email outsiders.' });
		expect(onsave).not.toHaveBeenCalled();
	});
	it('shows the hub message when the rules are refused', async () => {
		const saveRules = vi.fn(async () => {
			throw new Error('rules are too long');
		});
		setup({ saveRules });
		await settle();
		edit('[data-testid="bot-rules"] textarea', 'x');
		await submit();
		expect(q('[data-testid="bot-error"]')!.textContent).toContain('rules are too long');
	});
	it('a name change goes to onsave and leaves the rules alone', async () => {
		const { saveRules, onsave } = setup();
		await settle();
		edit('[data-testid="bot-name"] input', 'Atlas 2');
		await submit();
		expect(onsave).toHaveBeenCalledTimes(1);
		expect(onsave.mock.calls[0]![0].name).toBe('Atlas 2');
		expect(saveRules).not.toHaveBeenCalled();
	});
	it('never overwrites stored rules when they could not be loaded', async () => {
		const { saveRules, onsave } = setup({
			loadRules: async () => {
				throw new Error('down');
			}
		});
		await settle();
		expect(q('[data-testid="bot-rules-load-error"]')).not.toBeNull();
		edit('[data-testid="bot-name"] input', 'Atlas 3');
		await submit();
		expect(saveRules).not.toHaveBeenCalled();
		expect(onsave).toHaveBeenCalled();
	});
});
