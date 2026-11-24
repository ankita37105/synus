// Local types and pure helpers for the template components (design system v2, Phase 0).
// BotTemplate comes from $lib/bots/types; the review needs more than the card, so it is extended here.
import type { BotTemplate } from '$lib/bots/types';

export interface TemplateConnection {
	name: string;
	/** true when the user already has this connector set up */
	connected: boolean;
}

export interface TemplateRoutinePreview {
	name: string;
	/** human schedule, e.g. "Weekdays at 9:00 AM" */
	schedule: string;
}

/** What the install review shows. Everything in here comes from the template author: untrusted text. */
export interface TemplateDetail extends BotTemplate {
	instructions: string;
	memories: string[];
	routineList: TemplateRoutinePreview[];
	connections: TemplateConnection[];
	/** ISO time */
	updatedAt?: string;
}

export const TEMPLATE_CATEGORIES = [
	'All',
	'General',
	'Sales',
	'Marketing',
	'Support',
	'Engineering',
	'Ops',
	'Personal'
] as const;

/** Category '' or 'All' means every template. Search matches name, description, author, category, connectors. */
export function filterTemplates<T extends BotTemplate>(list: T[], query: string, category: string): T[] {
	const q = query.trim().toLowerCase();
	const cat = category.trim().toLowerCase();
	return list.filter((t) => {
		if (cat && cat !== 'all' && (t.category ?? '').toLowerCase() !== cat) return false;
		if (!q) return true;
		return [t.name, t.description, t.author ?? '', t.category ?? '', ...(t.connectors ?? [])].some((s) =>
			s.toLowerCase().includes(q)
		);
	});
}

/** First `max` connectors plus how many are left over. */
export function splitConnectors(list: string[] | undefined, max = 3): { shown: string[]; more: number } {
	const all = list ?? [];
	return { shown: all.slice(0, max), more: Math.max(0, all.length - max) };
}

export function plural(n: number, one: string, many: string): string {
	return `${n} ${n === 1 ? one : many}`;
}

/** The one-line "what gets shared" summary on the share card. */
export function shareSummary(memories: number, connectors: number): string {
	const kept =
		memories === 0 && connectors === 0
			? 'Keeping only the instructions'
			: `Keeping ${[
					memories ? plural(memories, 'memory', 'memories') : '',
					connectors ? plural(connectors, 'connector', 'connectors') : ''
				]
					.filter(Boolean)
					.join(' and ')}`;
	return `${kept}; leaving out personal memories, secrets and chat history.`;
}
