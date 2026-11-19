// Small accessibility helpers shared by Modal, Menu, the mobile drawer and radio groups.

/** Transition duration that honours prefers-reduced-motion (0 = no animation). */
export function dur(ms: number): number {
	if (typeof matchMedia === 'undefined') return ms;
	return matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : ms;
}

export const FOCUSABLE =
	'a[href],button:not([disabled]),input:not([disabled]):not([type="hidden"]),textarea:not([disabled]),select:not([disabled]),[tabindex]:not([tabindex="-1"])';

/** Visible, enabled focusable descendants (skips `inert` subtrees). */
export function focusables(root: HTMLElement): HTMLElement[] {
	return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
		(el) => !el.closest('[inert]') && el.getClientRects().length > 0
	);
}

/** Keep Tab / Shift+Tab inside `root`. Returns true when it handled the event. */
export function trapTab(e: KeyboardEvent, root: HTMLElement | null): boolean {
	if (e.key !== 'Tab' || !root) return false;
	const els = focusables(root);
	const first = els[0];
	const last = els[els.length - 1];
	if (!first || !last) {
		e.preventDefault();
		root.focus();
		return true;
	}
	const active = document.activeElement;
	if (e.shiftKey && (active === first || active === root)) {
		e.preventDefault();
		last.focus();
		return true;
	}
	if (!e.shiftKey && active === last) {
		e.preventDefault();
		first.focus();
		return true;
	}
	return false;
}

/**
 * Roving tabindex for a role="radiogroup": Arrow keys, Home and End move the selection.
 * Attach to the group's onkeydown.
 */
export function radioKeys(e: KeyboardEvent) {
	const keys = ['ArrowRight', 'ArrowDown', 'ArrowLeft', 'ArrowUp', 'Home', 'End'];
	if (!keys.includes(e.key)) return;
	const group = (e.currentTarget as HTMLElement | null) ?? null;
	if (!group) return;
	const radios = [...group.querySelectorAll<HTMLElement>('[role="radio"]:not([disabled])')];
	if (!radios.length) return;
	const i = radios.indexOf(document.activeElement as HTMLElement);
	let next = i;
	if (e.key === 'Home') next = 0;
	else if (e.key === 'End') next = radios.length - 1;
	else if (e.key === 'ArrowRight' || e.key === 'ArrowDown') next = (i + 1 + radios.length) % radios.length;
	else next = (i - 1 + radios.length) % radios.length;
	e.preventDefault();
	const el = radios[next];
	el?.focus();
	el?.click();
}

// ---- modal stack: only the topmost modal reacts to Escape; everything behind it is inert ----

const stack: HTMLElement[] = [];
const INERT_MARK = 'data-modal-inert';

function sync() {
	if (typeof document === 'undefined') return;
	const top = stack[stack.length - 1];
	for (const el of Array.from(document.body.children)) {
		if (!(el instanceof HTMLElement) || ['SCRIPT', 'STYLE', 'LINK'].includes(el.tagName)) continue;
		if (top && el !== top && !el.hasAttribute('data-keep-live')) {
			if (!el.hasAttribute('inert')) {
				el.setAttribute('inert', '');
				el.setAttribute(INERT_MARK, '');
			}
		} else if (el.hasAttribute(INERT_MARK)) {
			el.removeAttribute('inert');
			el.removeAttribute(INERT_MARK);
		}
	}
}

/** Svelte action: moves the node to <body> so the rest of the app can be made inert while it is open. */
export function portal(node: HTMLElement) {
	document.body.appendChild(node);
	// Svelte removes a block by walking its own sibling range, so a node moved to
	// <body> would be left behind if its owner is destroyed while it is open.
	return { destroy: () => node.remove() };
}

/** Put a modal's root on the stack and make everything behind it inert. */
export function registerModal(node: HTMLElement) {
	if (!stack.includes(node)) stack.push(node);
	sync();
}
export function unregisterModal(node: HTMLElement) {
	const i = stack.indexOf(node);
	if (i >= 0) stack.splice(i, 1);
	sync();
}

export function isTopModal(node: HTMLElement | null): boolean {
	return !!node && stack[stack.length - 1] === node;
}
