// Turns the one-line answer to "What's the main thing you want this bot to do?" into a first draft
// of the bot: a name, a short label and starting instructions. Pure and local (no model call), so
// the review step is instant and the person can change every part of it.

export const EXAMPLE_CHIPS: readonly string[] = [
	'Triage my inbox and draft replies',
	'Research a topic and summarise sources',
	'Review pull requests and flag risks',
	'Keep an eye on a website and tell me what changes',
	'Plan my week and remind me of deadlines',
	'Write and edit blog posts in my voice'
];

const NAMES = [
	'Atlas', 'Juniper', 'Pip', 'Sage', 'Orion', 'Mabel', 'Nico', 'Willow', 'Ember', 'Finch',
	'Marlo', 'Indigo', 'Poppy', 'Rex', 'Tilly', 'Zephyr'
] as const;

const LABELS: readonly [RegExp, string][] = [
	[/\b(email|inbox|mail|reply|replies)\b/i, 'Inbox'],
	[/\b(research|sources?|investigate|look up|find out)\b/i, 'Research'],
	[/\b(pull requests?|prs?|code|bugs?|deploy|review)\b/i, 'Engineering'],
	[/\b(blog|write|writing|edit|post|content|copy|draft)\b/i, 'Writing'],
	[/\b(calendar|schedule|plan|remind|deadline|meeting)\b/i, 'Planner'],
	[/\b(website|monitor|watch|alert|track|price)\b/i, 'Monitor'],
	[/\b(data|report|analy[sz]e|spreadsheet|metrics?)\b/i, 'Analytics'],
	[/\b(support|customers?|tickets?|help ?desk)\b/i, 'Support']
];

function hash(s: string): number {
	let h = 0;
	for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) >>> 0;
	return h;
}

/** a friendly first name; the same answer always gives the same name */
export function suggestName(answer: string): string {
	return NAMES[hash(answer.trim().toLowerCase()) % NAMES.length] ?? 'Atlas';
}

/** a short role for the label chip, or '' when nothing in the answer points to one */
export function suggestLabel(answer: string): string {
	for (const [re, label] of LABELS) if (re.test(answer)) return label;
	return '';
}

function sentence(answer: string): string {
	const t = answer.trim().replace(/\s+/g, ' ').replace(/[.!?\s]+$/, '');
	return t ? t.charAt(0).toLowerCase() + t.slice(1) : '';
}

/** starting instructions built from the answer; always editable in the review step */
export function draftInstructions(name: string, answer: string): string {
	const job = sentence(answer);
	if (!job) return '';
	return [
		`You are ${name.trim() || 'a helpful bot'}. Your main job: ${job}.`,
		'',
		'Keep replies short and plain. Ask before doing anything that cannot be undone, and say what you did when you finish.'
	].join('\n');
}

export interface BotDraft {
	name: string;
	label: string;
	instructions: string;
}

export function draftFromAnswer(answer: string): BotDraft {
	const name = suggestName(answer);
	return { name, label: suggestLabel(answer), instructions: draftInstructions(name, answer) };
}

/** first lines of the instructions for the read-only preview */
export function previewText(instructions: string, maxChars = 220): string {
	const t = instructions.trim();
	return t.length <= maxChars ? t : `${t.slice(0, maxChars).trimEnd()}…`;
}
