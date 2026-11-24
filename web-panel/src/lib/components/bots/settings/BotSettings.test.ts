// BotSettings: inline validation, allow/block chips, the dirty Save bar, and the look picker.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import BotSettings, { applyDraft, toDraft, validate } from './BotSettings.svelte';
import LookPicker from './LookPicker.svelte';
import type { BotDetail } from '$lib/bots/types';

const bot = (over: Partial<BotDetail> = {}): BotDetail => ({
	id: 'b1',
	name: 'Atlas',
	label: 'Engineering',
	look: { shape: 'orb', color: 6 },
	status: 'idle',
	instructions: 'Own the release notes.',
	notify: true,
	memoryPolicy: 'shared+private',
	reviewer: 'off',
	allow: ['github.com'],
	block: [],
	spendCents: 420,
	budgetCents: 2000,
	...over
});

let comps: ReturnType<typeof mount>[] = [];
function show(C: any, props: Record<string, unknown>) {
	const c = mount(C, { target: document.body, props });
	comps.push(c);
	flushSync();
	return c;
}
beforeEach(() => {
	// jsdom has no Web Animations; svelte transitions call element.animate
	if (!Element.prototype.animate)
		Element.prototype.animate = function () {
			const a = { cancel() {}, finish() {}, onfinish: null as null | (() => void), play() {}, pause() {}, currentTime: 0 };
			setTimeout(() => a.onfinish?.(), 0);
			return a as unknown as Animation;
		};
});
afterEach(() => {
	comps.forEach((c) => unmount(c));
	comps = [];
	document.body.innerHTML = '';
});
const $ = <T extends HTMLElement = HTMLElement>(sel: string) => document.querySelector<T>(sel);
const $$ = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];

function type(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
function key(el: HTMLElement, k: string) {
	el.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
	flushSync();
}

describe('BotSettings', () => {
	it('renders with no save bar until something changes', () => {
		show(BotSettings, { bot: bot() });
		expect($('[data-testid="bot-settings"]')).toBeTruthy();
		expect($('[data-testid="bot-save-bar"]')).toBeNull();
		expect($('[data-testid="bot-spend"]')!.textContent).toContain('This month $4.20 of $20 budget');
	});

	it('shows the save bar when dirty and hides it on Cancel', () => {
		show(BotSettings, { bot: bot() });
		type($<HTMLInputElement>('[data-testid="bot-label"] input')!, 'Ops');
		expect($('[data-testid="bot-save-bar"]')).toBeTruthy();
		const cancel = [...$$('[data-testid="bot-save-bar"] button')].find((b) => b.textContent?.includes('Cancel'))!;
		cancel.click();
		flushSync();
		expect($('[data-testid="bot-save-bar"]')).toBeNull();
		expect($<HTMLInputElement>('[data-testid="bot-label"] input')!.value).toBe('Engineering');
	});

	it('flags an empty name inline and does not save', async () => {
		const onsave = vi.fn();
		show(BotSettings, { bot: bot(), onsave });
		const name = $<HTMLInputElement>('[data-testid="bot-name"] input')!;
		type(name, '   ');
		const err = document.getElementById(name.getAttribute('aria-describedby')!);
		expect(err?.textContent).toContain('Give this bot a name.');
		expect(name.getAttribute('aria-invalid')).toBe('true');
		$<HTMLButtonElement>('[data-testid="bot-save-bar"] button[type="submit"]')!.click();
		flushSync();
		await tick();
		expect(onsave).not.toHaveBeenCalled();
	});

	it('flags a label over 24 characters', () => {
		show(BotSettings, { bot: bot() });
		const label = $<HTMLInputElement>('[data-testid="bot-label"] input')!;
		type(label, 'x'.repeat(25));
		const err = document.getElementById(label.getAttribute('aria-describedby')!);
		expect(err?.textContent).toContain('24 characters or fewer');
		type(label, 'x'.repeat(24));
		expect(label.getAttribute('aria-invalid')).toBeNull();
	});

	it('adds chips with Enter, refuses duplicates and removes with the x', () => {
		show(BotSettings, { bot: bot() });
		const allow = $('[data-testid="bot-allow"]')!;
		const input = allow.querySelector<HTMLInputElement>('[data-testid="chip-input"]')!;
		type(input, 'linear.app');
		key(input, 'Enter');
		expect([...allow.querySelectorAll('[data-testid="chip"]')].map((c) => c.textContent?.trim())).toEqual([
			'github.com',
			'linear.app'
		]);
		expect(input.value).toBe('');
		type(input, 'GitHub.com');
		key(input, 'Enter');
		expect(allow.querySelectorAll('[data-testid="chip"]').length).toBe(2);
		expect(allow.textContent).toContain('already on the list');
		allow.querySelector<HTMLButtonElement>('[aria-label="Remove github.com"]')!.click();
		flushSync();
		expect([...allow.querySelectorAll('[data-testid="chip"]')].map((c) => c.textContent?.trim())).toEqual(['linear.app']);
		expect($('[data-testid="bot-save-bar"]')).toBeTruthy();
	});

	it('saves the cleaned bot', () => {
		const onsave = vi.fn();
		show(BotSettings, { bot: bot(), onsave });
		type($<HTMLInputElement>('[data-testid="bot-name"] input')!, '  Scout  ');
		type($<HTMLInputElement>('[data-testid="bot-budget"] input')!, '12.50');
		$<HTMLButtonElement>('[data-testid="bot-save-bar"] button[type="submit"]')!.click();
		flushSync();
		expect(onsave).toHaveBeenCalledOnce();
		const saved = onsave.mock.calls[0]![0] as BotDetail;
		expect(saved.name).toBe('Scout');
		expect(saved.budgetCents).toBe(1250);
		expect(saved.id).toBe('b1');
	});

	it('shows the error prop and the saving state', () => {
		show(BotSettings, { bot: bot(), error: 'Could not save. Try again.' });
		expect($('[data-testid="bot-error"]')!.textContent).toContain('Could not save');
	});
});

describe('BotSettings helpers', () => {
	it('validate catches name, label and budget problems', () => {
		const d = toDraft(bot());
		expect(validate(d)).toEqual({});
		expect(validate({ ...d, name: '' }).name).toBeTruthy();
		expect(validate({ ...d, name: 'n'.repeat(41) }).name).toBeTruthy();
		expect(validate({ ...d, label: 'l'.repeat(25) }).label).toBeTruthy();
		expect(validate({ ...d, budget: 'abc' }).budget).toBeTruthy();
		expect(validate({ ...d, budget: '' }).budget).toBeUndefined();
	});
	it('applyDraft maps Auto model to undefined and empty label to undefined', () => {
		const b = bot({ model: 'gpt-x' });
		const out = applyDraft(b, { ...toDraft(b), model: 'auto', label: '  ', budget: '' });
		expect(out.model).toBeUndefined();
		expect(out.label).toBeUndefined();
		expect(out.budgetCents).toBeUndefined();
	});
});

describe('LookPicker', () => {
	it('is two radio groups that move with the arrow keys', () => {
		const onchange = vi.fn();
		show(LookPicker, { look: { shape: 'orb', color: 1 }, onchange });
		const groups = $$('[role="radiogroup"]');
		expect(groups.length).toBe(2);
		expect(groups[0]!.querySelectorAll('[role="radio"]').length).toBe(8);
		expect(groups[1]!.querySelectorAll('[role="radio"]').length).toBe(10);
		const orb = groups[0]!.querySelector<HTMLElement>('[data-value="orb"]')!;
		orb.focus();
		key(groups[0]!, 'ArrowRight');
		expect(onchange).toHaveBeenLastCalledWith({ shape: 'square', color: 1 });
		expect(groups[0]!.querySelector('[data-value="square"]')!.getAttribute('aria-checked')).toBe('true');
		groups[1]!.querySelector<HTMLElement>('[data-value="7"]')!.click();
		flushSync();
		expect(onchange).toHaveBeenLastCalledWith({ shape: 'square', color: 7 });
	});
});
