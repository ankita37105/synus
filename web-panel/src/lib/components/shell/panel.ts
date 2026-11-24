// Shared bits for the bot-first shell's right panel (RightPanel, PanelSection, PanelEmpty).
// Local to the shell until Phase 1 decides whether these belong in $lib/bots/types.ts.

/** One tab in the right panel header. `icon` is an Icon name; unknown names are ignored. */
export interface PanelTab {
	id: string;
	label: string;
	/** small number beside the label, e.g. routines due or files made */
	count?: number;
	icon?: string;
}

/** A drill-in sub-view header: ‹ label, replacing the tabs until `onback` runs. */
export interface PanelBack {
	label: string;
	onback: () => void;
}

/** How the panel shows: `auto` docks at ≥1024px and becomes a bottom sheet below it. */
export type PanelMode = 'auto' | 'docked' | 'sheet';

/** The width where the panel docks beside the chat instead of opening as a sheet (Tailwind `lg`). */
export const DOCK_QUERY = '(min-width: 1024px)';

/**
 * Roving focus for a role="tablist": the index the key moves to, or -1 when the key is not
 * a tab-navigation key. Horizontal list: Left/Right wrap, Home/End jump.
 */
export function nextTabIndex(key: string, i: number, n: number): number {
	if (n <= 0) return -1;
	switch (key) {
		case 'ArrowRight':
			return (i + 1 + n) % n;
		case 'ArrowLeft':
			return (i - 1 + n) % n;
		case 'Home':
			return 0;
		case 'End':
			return n - 1;
		default:
			return -1;
	}
}

/** Short count text for a tab badge: 1-99 as is, larger as 99+, nothing for 0 / undefined. */
export function countText(n: number | undefined): string {
	if (!n || n < 0) return '';
	return n > 99 ? '99+' : String(n);
}

/** A sheet drag of this many px (or a fast flick) closes it. */
export const SHEET_CLOSE_PX = 96;
export function shouldCloseSheet(dy: number, ms: number): boolean {
	if (dy <= 0) return false;
	return dy >= SHEET_CLOSE_PX || (ms > 0 && dy / ms > 0.6 && dy > 24);
}
