// Smoke test: ComposerV2 swaps mic/Send/Stop, opens the mention menu and picks with the keyboard.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComposerV2 from './ComposerV2.svelte';
import type { BotSummary } from '$lib/bots/types';

const bots: BotSummary[] = [
	{ id: 'a', name: 'Gus', look: { shape: 'orb', color: 1 }, status: 'idle' },
	{ id: 'b', name: 'Analytics Agent', label: 'Growth', look: { shape: 'hex', color: 6 }, status: 'idle' }
];
let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});
function show(props: Record<string, unknown>) {
	comps.push(mount(ComposerV2, { target: document.body, props: { botName: 'Gus', bots, onsend: () => {}, micEnv: {}, ...props } as any }));
	flushSync();
}
const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
const input = () => q('composer-v2-input') as HTMLTextAreaElement;
function type(v: string) {
	const el = input();
	el.focus();
	el.value = v;
	el.setSelectionRange(v.length, v.length);
	el.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
const key = (k: string) => {
	input().dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
	flushSync();
};

describe('ComposerV2', () => {
	it('shows the mic when empty and Send with text, and sends', async () => {
		const onsend = vi.fn();
		show({ onsend });
		expect(input().placeholder).toBe('Message Gus');
		expect(q('mic-button')).not.toBeNull();
		expect(q('mic')!.dataset.error).toBe('unsupported');
		type('hello');
		expect(q('composer-v2-send')).not.toBeNull();
		expect(q('mic-button')).toBeNull();
		key('Enter');
		await tick();
		expect(onsend).toHaveBeenCalledWith('hello', []);
	});

	it('running: Stop takes the slot and the placeholder changes', () => {
		const onstop = vi.fn();
		show({ running: true, onstop });
		expect(input().placeholder).toBe('Add a message — Gus will pick it up');
		q('composer-v2-stop')!.click();
		expect(onstop).toHaveBeenCalled();
	});

	it('opens the mention menu and picks with arrows + Enter', async () => {
		const onsend = vi.fn();
		show({ onsend });
		type('ask @');
		expect(q('mention-menu')).not.toBeNull();
		expect(input().getAttribute('aria-expanded')).toBe('true');
		expect(input().getAttribute('aria-activedescendant')).toMatch(/-opt-0$/);
		key('ArrowDown');
		expect(input().getAttribute('aria-activedescendant')).toMatch(/-opt-1$/);
		key('ArrowDown'); // wraps to Gus
		expect(input().getAttribute('aria-activedescendant')).toMatch(/-opt-0$/);
		key('ArrowUp'); // wraps back to Analytics Agent
		key('Enter');
		await tick();
		flushSync();
		expect(input().value).toBe('ask @Analytics Agent ');
		expect(onsend).not.toHaveBeenCalled();
		expect(q('mention-menu')).toBeNull();
	});

	it('Escape closes the menu for that token', () => {
		show({});
		type('@g');
		expect(q('mention-menu')).not.toBeNull();
		key('Escape');
		expect(q('mention-menu')).toBeNull();
	});
});
