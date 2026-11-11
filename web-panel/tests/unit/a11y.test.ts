import { afterEach, describe, expect, it } from 'vitest';
import { isTopModal, radioKeys, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';
import { toast } from '$lib/state/toast.svelte';

afterEach(() => {
	document.body.innerHTML = '';
});

function key(k: string, shiftKey = false) {
	return new KeyboardEvent('keydown', { key: k, shiftKey, bubbles: true, cancelable: true });
}

describe('modal stack', () => {
	it('makes everything behind the top modal inert, and restores it', () => {
		const app = document.createElement('div');
		const toasts = document.createElement('div');
		toasts.setAttribute('data-keep-live', '');
		const a = document.createElement('div');
		const b = document.createElement('div');
		document.body.append(app, toasts, a, b);

		registerModal(a);
		expect(app.hasAttribute('inert')).toBe(true);
		expect(toasts.hasAttribute('inert')).toBe(false);
		expect(a.hasAttribute('inert')).toBe(false);
		expect(isTopModal(a)).toBe(true);

		registerModal(b); // nested modal: only b is on top, a is inert too
		expect(isTopModal(a)).toBe(false);
		expect(isTopModal(b)).toBe(true);
		expect(a.hasAttribute('inert')).toBe(true);

		unregisterModal(b);
		expect(isTopModal(a)).toBe(true);
		expect(a.hasAttribute('inert')).toBe(false);
		expect(app.hasAttribute('inert')).toBe(true);

		unregisterModal(a);
		expect(app.hasAttribute('inert')).toBe(false);
	});

	it('does not remove inert that someone else set', () => {
		const other = document.createElement('div');
		other.setAttribute('inert', '');
		const m = document.createElement('div');
		document.body.append(other, m);
		registerModal(m);
		unregisterModal(m);
		expect(other.hasAttribute('inert')).toBe(true);
	});
});

describe('radio group keys', () => {
	function group() {
		const g = document.createElement('div');
		g.setAttribute('role', 'radiogroup');
		const clicked: string[] = [];
		for (const name of ['a', 'b', 'c']) {
			const r = document.createElement('button');
			r.setAttribute('role', 'radio');
			r.textContent = name;
			r.addEventListener('click', () => clicked.push(name));
			g.append(r);
		}
		g.addEventListener('keydown', radioKeys);
		document.body.append(g);
		return { g, radios: [...g.querySelectorAll<HTMLElement>('[role=radio]')], clicked };
	}
	it('arrow keys move focus and selection, wrapping around', () => {
		const { radios, clicked } = group();
		radios[0]!.focus();
		radios[0]!.dispatchEvent(key('ArrowRight'));
		expect(document.activeElement).toBe(radios[1]);
		radios[1]!.dispatchEvent(key('ArrowDown'));
		radios[2]!.dispatchEvent(key('ArrowRight'));
		expect(document.activeElement).toBe(radios[0]);
		radios[0]!.dispatchEvent(key('ArrowLeft'));
		expect(document.activeElement).toBe(radios[2]);
		expect(clicked).toEqual(['b', 'c', 'a', 'c']);
	});
	it('Home and End jump to the ends', () => {
		const { radios } = group();
		radios[1]!.focus();
		radios[1]!.dispatchEvent(key('End'));
		expect(document.activeElement).toBe(radios[2]);
		radios[2]!.dispatchEvent(key('Home'));
		expect(document.activeElement).toBe(radios[0]);
	});
});

describe('focus trap', () => {
	it('wraps Tab and Shift+Tab inside the container', () => {
		const root = document.createElement('div');
		root.tabIndex = -1;
		const first = document.createElement('button');
		const last = document.createElement('button');
		root.append(first, last);
		document.body.append(root);
		// jsdom has no layout: make the buttons count as rendered
		for (const b of [first, last]) b.getClientRects = () => [{}] as unknown as DOMRectList;

		last.focus();
		const fwd = key('Tab');
		expect(trapTab(fwd, root)).toBe(true);
		expect(fwd.defaultPrevented).toBe(true);
		expect(document.activeElement).toBe(first);

		const back = key('Tab', true);
		expect(trapTab(back, root)).toBe(true);
		expect(document.activeElement).toBe(last);

		first.focus();
		expect(trapTab(key('Tab'), root)).toBe(false); // middle of the loop: the browser handles it
	});
});

describe('toasts', () => {
	it('stop counting down while hovered or focused', async () => {
		const id = toast.info('Saved');
		toast.pause(id);
		await new Promise((r) => setTimeout(r, 20));
		expect(toast.items.some((t) => t.id === id)).toBe(true);
		toast.dismiss(id);
		expect(toast.items.some((t) => t.id === id)).toBe(false);
	});
});
