// Keyboard shortcuts of the app shell: matching is pure (tested); the palette component acts on it.

export type ShortcutId =
	| 'palette'
	| 'new-chat'
	| 'new-channel'
	| 'bot-jump'
	| 'bot-prev'
	| 'bot-next'
	| 'toggle-rail'
	| 'search'
	| 'help';

export interface Match {
	id: ShortcutId;
	/** 1..9 for bot-jump */
	n?: number;
}

/** true when typing goes to this element (input, textarea, select, contenteditable) */
export function isTypingTarget(t: EventTarget | null): boolean {
	const el = t as HTMLElement | null;
	if (!el || typeof el.tagName !== 'string') return false;
	if (el.isContentEditable) return true;
	const tag = el.tagName;
	if (tag === 'TEXTAREA' || tag === 'SELECT') return true;
	if (tag === 'INPUT') {
		const type = (el as HTMLInputElement).type;
		return !['checkbox', 'radio', 'button', 'submit', 'reset', 'range', 'file'].includes(type);
	}
	return false;
}

type KeyLike = Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'shiftKey' | 'altKey'>;

/** Which shortcut an event is, ignoring where focus is. */
export function matchShortcut(e: KeyLike): Match | null {
	const mod = e.ctrlKey || e.metaKey;
	const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
	if (mod && !e.altKey) {
		if (k === 'k' && !e.shiftKey) return { id: 'palette' };
		if (k === 'n') return { id: e.shiftKey ? 'new-channel' : 'new-chat' };
		if (k === 'f' && e.shiftKey) return { id: 'search' };
		if (k === 'b' && !e.shiftKey) return { id: 'toggle-rail' };
		if (k === '/' && !e.shiftKey) return { id: 'help' };
		if (!e.shiftKey && /^[1-9]$/.test(k)) return { id: 'bot-jump', n: Number(k) };
		return null;
	}
	if (e.altKey && !mod && !e.shiftKey) {
		if (k === 'ArrowUp') return { id: 'bot-prev' };
		if (k === 'ArrowDown') return { id: 'bot-next' };
	}
	if (!mod && !e.altKey && k === '?') return { id: 'help' };
	return null;
}

/** Shortcuts that still fire while typing in a field. */
export const WORKS_WHILE_TYPING: ShortcutId[] = ['palette'];

/** Bot order for Ctrl+1..9 and Alt+Up/Down: pinned first, then the rest in sidebar order. */
export function botOrder<T extends { id: string; pinned?: boolean }>(visible: T[]): T[] {
	return [...visible.filter((b) => b.pinned), ...visible.filter((b) => !b.pinned)];
}

/** The bot Alt+Up/Down lands on (wraps; no current bot: first or last). */
export function adjacentBot(ids: string[], current: string | null, dir: 1 | -1): string | null {
	if (!ids.length) return null;
	const i = current ? ids.indexOf(current) : -1;
	if (i < 0) return (dir === 1 ? ids[0] : ids[ids.length - 1]) ?? null;
	return ids[(i + dir + ids.length) % ids.length] ?? null;
}

export interface ShortcutRow {
	keys: string[];
	label: string;
}
/** For the "?" sheet. "Mod" shows as Ctrl or the Command key. */
export const SHORTCUT_ROWS: ShortcutRow[] = [
	{ keys: ['Mod', 'K'], label: 'Command palette' },
	{ keys: ['Mod', 'N'], label: 'New chat with this bot' },
	{ keys: ['Mod', 'Shift', 'N'], label: 'New channel' },
	{ keys: ['Mod', '1 to 9'], label: 'Jump to a pinned or first bot' },
	{ keys: ['Alt', 'Up / Down'], label: 'Previous or next bot' },
	{ keys: ['Mod', 'B'], label: 'Collapse or expand the sidebar' },
	{ keys: ['Mod', 'Shift', 'F'], label: 'Search messages' },
	{ keys: ['Mod', ','], label: 'Settings' },
	{ keys: ['?'], label: 'This sheet' }
];
