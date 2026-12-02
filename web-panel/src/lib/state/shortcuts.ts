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
	/** the Alt-based alternative (works where the browser reserves Ctrl+N and friends) */
	alt?: boolean;
	/** a plain key with no modifier ("?"): ignored while typing */
	bare?: boolean;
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

type KeyLike = Pick<KeyboardEvent, 'key' | 'ctrlKey' | 'metaKey' | 'shiftKey' | 'altKey'> & { code?: string };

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
	// Alt alone. AltGr is Ctrl+Alt on Windows and types characters, so any Ctrl/Meta means "not ours".
	if (e.altKey && !mod) {
		if (!e.shiftKey) {
			if (k === 'ArrowUp') return { id: 'bot-prev' };
			if (k === 'ArrowDown') return { id: 'bot-next' };
		}
		// Option+letter is a dead key on macOS (key is "Dead" or a symbol), so prefer the physical key
		const code = e.code ?? '';
		const letter = code === 'KeyN' ? 'n' : k;
		if (letter === 'n') return { id: e.shiftKey ? 'new-channel' : 'new-chat', alt: true };
		const digit = /^Digit([1-9])$/.exec(code)?.[1] ?? (/^[1-9]$/.test(k) ? k : undefined);
		if (!e.shiftKey && digit) return { id: 'bot-jump', n: Number(digit), alt: true };
		return null;
	}
	if (!mod && !e.altKey && k === '?') return { id: 'help', bare: true };
	return null;
}

/** Shortcuts that still fire while typing in a field: everything modified. Only the bare "?" is ignored. */
export const WORKS_WHILE_TYPING: ShortcutId[] = [
	'palette', 'new-chat', 'new-channel', 'bot-jump', 'bot-prev', 'bot-next', 'toggle-rail', 'search'
];

/** Whether this match may fire while focus is in a text field. */
export function worksWhileTyping(m: Match): boolean {
	return !m.bare;
}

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
	{ keys: ['Alt', 'N'], label: 'New chat (works in every browser)' },
	{ keys: ['Mod', 'Shift', 'N'], label: 'New channel' },
	{ keys: ['Alt', 'Shift', 'N'], label: 'New channel (works in every browser)' },
	{ keys: ['Mod', '1 to 9'], label: 'Jump to a pinned or first bot' },
	{ keys: ['Alt', '1 to 9'], label: 'Jump to a bot (works in every browser)' },
	{ keys: ['Alt', 'Up / Down'], label: 'Previous or next bot' },
	{ keys: ['Mod', 'B'], label: 'Collapse or expand the sidebar' },
	{ keys: ['Mod', 'Shift', 'F'], label: 'Search messages' },
	{ keys: ['Mod', ','], label: 'Settings' },
	{ keys: ['?'], label: 'This sheet' }
];
