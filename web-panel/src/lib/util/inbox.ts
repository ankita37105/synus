// Inbox mapping: GET /api/inbox items -> the four sections of the page, newest first.
import type { InboxItem, InboxKind } from '$lib/api/board';

export interface InboxSection {
	kind: InboxKind;
	title: string;
	testid: string;
	items: InboxItem[];
}

const ORDER: { kind: InboxKind; title: string; testid: string }[] = [
	{ kind: 'approval', title: 'Approvals', testid: 'inbox-approvals' },
	{ kind: 'blocked', title: 'Blocked', testid: 'inbox-blocked' },
	{ kind: 'failed_run', title: 'Failed runs', testid: 'inbox-failed' },
	{ kind: 'routine_result', title: 'Routine results', testid: 'inbox-results' }
];

/** only the sections that have items, in a fixed order, each newest first */
export function inboxSections(items: InboxItem[]): InboxSection[] {
	return ORDER.map((o) => ({ ...o, items: items.filter((i) => i.kind === o.kind).sort((a, b) => b.at - a.at) })).filter(
		(s) => s.items.length
	);
}

/** where an inbox row goes: its chat, else its board, else nowhere */
export function inboxHref(i: InboxItem): string {
	if (i.thread_id) return `/chat/${i.thread_id}`;
	return '';
}
