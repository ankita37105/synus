// RightPanel: tabs pattern (roles, aria-controls, arrow keys), back drill-in, collapse, sheet
// (Escape / overlay close)
// Raw test snippets are static, so tab switches are checked through ARIA state, not body text., plus the pure helpers in panel.ts.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import RightPanel from './RightPanel.svelte';
import { countText, nextTabIndex, shouldCloseSheet } from './panel';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});

const body = createRawSnippet((id: () => string) => ({ render: () => `<p class="content">${id()}</p>` }));
const tabs = [
	{ id: 'routines', label: 'Routines', count: 3, icon: 'clock' },
	{ id: 'threads', label: 'Threads' },
	{ id: 'files', label: 'Files', count: 120 }
];

function show(props: Record<string, unknown>) {
	const c = mount(RightPanel, { target: document.body, props: { children: body, ...props } as any });
	comps.push(c);
	flushSync();
	return c;
}
const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
const tabEls = () => [...document.querySelectorAll<HTMLElement>('[data-testid="right-panel-tab"]')];

describe('panel helpers', () => {
	it('moves through tabs with wrap, Home and End', () => {
		expect(nextTabIndex('ArrowRight', 2, 3)).toBe(0);
		expect(nextTabIndex('ArrowLeft', 0, 3)).toBe(2);
		expect(nextTabIndex('Home', 2, 3)).toBe(0);
		expect(nextTabIndex('End', 0, 3)).toBe(2);
		expect(nextTabIndex('a', 0, 3)).toBe(-1);
		expect(nextTabIndex('ArrowRight', 0, 0)).toBe(-1);
	});
	it('formats counts', () => {
		expect(countText(undefined)).toBe('');
		expect(countText(0)).toBe('');
		expect(countText(7)).toBe('7');
		expect(countText(120)).toBe('99+');
	});
	it('closes the sheet past the threshold or on a flick', () => {
		expect(shouldCloseSheet(20, 300)).toBe(false);
		expect(shouldCloseSheet(120, 600)).toBe(true);
		expect(shouldCloseSheet(40, 40)).toBe(true);
		expect(shouldCloseSheet(-50, 10)).toBe(false);
	});
});

describe('RightPanel docked', () => {
	it('renders an accessible tablist and falls back to the first tab', () => {
		show({ tabs, mode: 'docked', title: 'Gus' });
		const panel = q('right-panel')!;
		expect(panel.tagName).toBe('ASIDE');
		expect(panel.dataset.mode).toBe('docked');
		expect(panel.getAttribute('aria-label')).toBe('Gus');
		const t = tabEls();
		expect(t).toHaveLength(3);
		expect(t[0].getAttribute('aria-selected')).toBe('true');
		expect(t[0].tabIndex).toBe(0);
		expect(t[1].tabIndex).toBe(-1);
		const bodyEl = q('right-panel-body')!;
		expect(bodyEl.getAttribute('role')).toBe('tabpanel');
		expect(t[0].getAttribute('aria-controls')).toBe(bodyEl.id);
		expect(bodyEl.getAttribute('aria-labelledby')).toBe(t[0].id);
		expect(bodyEl.textContent).toContain('routines');
		expect(t[2].textContent).toContain('99+');
	});

	it('arrow keys move and select tabs', async () => {
		show({ tabs, mode: 'docked' });
		const t = tabEls();
		t[0].focus();
		t[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
		flushSync();
		await new Promise((r) => setTimeout(r, 0));
		const after = tabEls();
		expect(after[2].getAttribute('aria-selected')).toBe('true');
		expect(after[2].tabIndex).toBe(0);
		expect(document.activeElement).toBe(after[2]);
		expect(q('right-panel-body')!.getAttribute('aria-labelledby')).toBe(after[2].id);
	});

	it('click selects; collapse closes and calls onclose', () => {
		const onclose = vi.fn();
		show({ tabs, mode: 'docked', onclose });
		tabEls()[1].click();
		flushSync();
		expect(tabEls()[1].getAttribute('aria-selected')).toBe('true');
		q('right-panel-close')!.click();
		flushSync();
		expect(onclose).toHaveBeenCalledOnce();
		expect(q('right-panel')).toBeNull();
	});

	it('a back header replaces the tabs and Escape goes back', () => {
		const onback = vi.fn();
		show({ tabs, mode: 'docked', back: { label: 'Routine', onback } });
		expect(tabEls()).toHaveLength(0);
		expect(q('right-panel-back')!.textContent).toContain('Routine');
		expect(q('right-panel-body')!.getAttribute('role')).toBe('region');
		q('right-panel')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		expect(onback).toHaveBeenCalledOnce();
		q('right-panel-back')!.click();
		expect(onback).toHaveBeenCalledTimes(2);
	});

	it('shows the gear only with onsettings, and the wide flag', () => {
		const onsettings = vi.fn();
		show({ title: 'landing.html', mode: 'docked', wide: true, onsettings });
		expect(q('right-panel')!.dataset.wide).toBe('true');
		q('right-panel-settings')!.click();
		expect(onsettings).toHaveBeenCalledOnce();
	});
});

describe('RightPanel sheet', () => {
	it('is a modal dialog; Escape and the overlay close it', () => {
		const onclose = vi.fn();
		show({ tabs, mode: 'sheet', title: 'Gus', onclose });
		const dlg = q('right-panel')!;
		expect(dlg.getAttribute('role')).toBe('dialog');
		expect(dlg.getAttribute('aria-modal')).toBe('true');
		expect(q('right-panel-sheet')!.parentElement).toBe(document.body);
		dlg.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		flushSync();
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('overlay click closes; contained sheets stay in place', () => {
		const onclose = vi.fn();
		const host = document.createElement('div');
		host.id = 'host';
		document.body.appendChild(host);
		const c = mount(RightPanel, { target: host, props: { children: body, tabs, mode: 'sheet', contained: true, onclose } as any });
		comps.push(c);
		flushSync();
		expect(q('right-panel-sheet')!.parentElement).toBe(host);
		q('right-panel-overlay')!.click();
		flushSync();
		expect(onclose).toHaveBeenCalledOnce();
	});
});
