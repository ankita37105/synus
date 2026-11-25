// Pure logic for the "New bot" interview (NewBotInterview.svelte): the answers, what is sent to
// POST /api/templates/propose, and small helpers for the proposal card.
import type { ChoiceOption } from '$lib/bots/types';
import type { Manifest, ProposeAnswers } from '$lib/api/templates';

export type WhenValue = 'ask' | 'morning' | 'weekday' | 'weekly';

export const WHEN_OPTIONS: (ChoiceOption & { value: WhenValue; text: string })[] = [
	{ value: 'ask', label: 'Only when I ask', text: 'On request' },
	{ value: 'morning', label: 'Every morning', text: 'Every morning' },
	{ value: 'weekday', label: 'Every weekday', text: 'Every weekday' },
	{ value: 'weekly', label: 'Once a week', text: 'Once a week' }
];

/** What `when` the hub gets for a pick. A typed answer is sent as typed. */
export function whenText(value: string, typed?: string): string {
	const o = WHEN_OPTIONS.find((x) => x.value === value);
	return o ? o.text : (typed ?? value).trim();
}

/** Suggested connectors for step 3 (catalog ids with names; the hub matches by name or id). */
export const APP_SUGGESTIONS: { value: string; label: string }[] = [
	{ value: 'Gmail', label: 'Gmail' },
	{ value: 'Slack', label: 'Slack' },
	{ value: 'GitHub', label: 'GitHub' }
];

/** Split a typed list of apps ("Slack, Notion and Linear") into names. */
export function parseApps(text: string): string[] {
	return text
		.split(/,|;|\band\b|&|\n/i)
		.map((s) => s.trim())
		.filter(Boolean)
		.slice(0, 12);
}

const SMALL = new Set(['a', 'an', 'the', 'my', 'me', 'i', 'to', 'of', 'for', 'and', 'that', 'it', 'be', 'can', 'will', 'please', 'want', 'need', 'should', 'bot', 'help']);

/** A short suggested name from the job text: "Watch my GitHub releases" -> "Watch GitHub Releases". */
export function suggestName(job: string): string {
	const words = job
		.replace(/[^\p{L}\p{N}\s'-]/gu, ' ')
		.split(/\s+/)
		.filter((w) => w && !SMALL.has(w.toLowerCase()));
	const picked = words.slice(0, 3).map((w) => w.charAt(0).toUpperCase() + w.slice(1));
	return picked.join(' ').slice(0, 40) || 'New bot';
}

export interface InterviewAnswers {
	job: string;
	when: string;
	apps: string[];
	name: string;
}

export function toProposeBody(a: InterviewAnswers): ProposeAnswers {
	const body: ProposeAnswers = { job: a.job.trim() };
	if (a.when.trim()) body.when = a.when.trim();
	if (a.apps.length) body.apps = a.apps;
	if (a.name.trim()) body.name = a.name.trim().slice(0, 40);
	return body;
}

/** First lines of the instructions for the proposal card, never longer than `max` chars. */
export function instructionsPreview(text: string, max = 280): string {
	const t = text.trim();
	return t.length <= max ? t : `${t.slice(0, max).trimEnd()}…`;
}

/** The proposal card's detail block: plain text. */
export function proposalDetail(m: Manifest, connectorNames: string[]): string {
	const routines = (m.routines ?? []).length
		? (m.routines ?? []).map((r) => `- ${r.name}: ${r.when} (off until you turn it on)`).join('\n')
		: '- none (works when you ask)';
	return [
		`Name: ${m.name}${m.label ? ` · ${m.label}` : ''}`,
		`Look: ${m.look.shape}, colour ${m.look.color}`,
		`Instructions: ${instructionsPreview(m.instructions)}`,
		`Routines:\n${routines}`,
		`Apps: ${connectorNames.length ? connectorNames.join(', ') : 'none'}`
	].join('\n');
}
