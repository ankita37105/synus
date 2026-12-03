// Pure helpers of the live work view (AgentLiveView): what kind of step a tool call is, how to read
// its command / output / file / diff out of what the hub sends, which images belong to which step,
// the "Now" line and the auto-follow rule. No state and no DOM, so all of it is unit tested.
//
// What the hub sends today (see docs/SYNUS-API.md, the `step` and `agent_step` events): per step a
// `tool`, a `detail` (the call's JSON arguments, cut at 2 KB, or plain text) when it starts, and a
// `result` preview (<= 2 KB) when it ends. While a command runs, `step_output` events (links with
// live_output) append its output to `live`, which the end event replaces with the final output.
import type { IconName } from '$lib/components/Icon.svelte';
import type { AgentFile, FileInfo } from '$lib/api/types';
import { looseArgs, stepView } from '$lib/util/steps';

export type LiveStatus = 'queued' | 'running' | 'waiting' | 'paused' | 'done' | 'failed' | 'stopped';
export type StepState = 'running' | 'done' | 'error';

export interface LiveStep {
	step_id: string;
	title: string;
	state: StepState;
	tool?: string | undefined;
	detail?: string | undefined;
	result?: string | undefined;
	/** live output while the step runs (bot's own run only); gone once the step ends */
	live?: string | undefined;
	elapsed_ms: number;
	/** unix ms; only helper agents carry it */
	started_at?: number | undefined;
}

// ---- status ----

export interface StatusInfo {
	label: string;
	/** colour family of the pill */
	tone: 'running' | 'waiting' | 'done' | 'error' | 'idle';
	/** the agent is still working (or could resume): the view keeps following it */
	open: boolean;
}

export function statusInfo(s: LiveStatus): StatusInfo {
	switch (s) {
		case 'running':
			return { label: 'Running', tone: 'running', open: true };
		case 'waiting':
			return { label: 'Waiting', tone: 'waiting', open: true };
		case 'queued':
			return { label: 'Queued', tone: 'idle', open: true };
		case 'paused':
			return { label: 'Paused', tone: 'idle', open: true };
		case 'done':
			return { label: 'Done', tone: 'done', open: false };
		case 'failed':
			return { label: 'Failed', tone: 'error', open: false };
		default:
			return { label: 'Stopped', tone: 'idle', open: false };
	}
}

/** "0:07", "4:05", "1:02:03" for a running clock */
export function clock(msTotal: number): string {
	const s = Math.max(0, Math.floor(msTotal / 1000));
	const h = Math.floor(s / 3600);
	const m = Math.floor((s % 3600) / 60);
	const ss = String(s % 60).padStart(2, '0');
	return h ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${m}:${ss}`;
}

// ---- step kinds ----

export type StepKind =
	| 'command'
	| 'code'
	| 'file-read'
	| 'file-write'
	| 'file-edit'
	| 'web'
	| 'browser'
	| 'search'
	| 'delegate'
	| 'image'
	| 'connector'
	| 'schedule'
	| 'vault'
	| 'plan'
	| 'other';

export const KIND_META: Record<StepKind, { icon: IconName; label: string }> = {
	command: { icon: 'terminal', label: 'Command' },
	code: { icon: 'code', label: 'Code' },
	'file-read': { icon: 'file', label: 'Read file' },
	'file-write': { icon: 'file', label: 'Write file' },
	'file-edit': { icon: 'file', label: 'Edit file' },
	web: { icon: 'globe', label: 'Web' },
	browser: { icon: 'monitor', label: 'Browser' },
	search: { icon: 'search', label: 'Search' },
	delegate: { icon: 'users', label: 'Delegate' },
	image: { icon: 'image', label: 'Image' },
	connector: { icon: 'plug', label: 'App' },
	schedule: { icon: 'clock', label: 'Schedule' },
	vault: { icon: 'key', label: 'Login' },
	plan: { icon: 'layers', label: 'Plan' },
	other: { icon: 'bolt', label: 'Step' }
};

const CONNECTOR = /^(gmail|calendar|drive|github)_/;

export function classifyStep(s: Pick<LiveStep, 'tool' | 'title'>): StepKind {
	const tool = (s.tool ?? '').toLowerCase();
	switch (tool) {
		case 'terminal':
		case 'shell':
		case 'bash':
			return 'command';
		case 'execute_code':
			return 'code';
		case 'read_file':
			return 'file-read';
		case 'write_file':
		case 'create_file':
			return 'file-write';
		case 'patch':
		case 'edit_file':
		case 'editor':
			return 'file-edit';
		case 'web_search':
		case 'search_files':
			return 'search';
		case 'fetch_url':
		case 'web_extract':
		case 'web_fetch':
			return 'web';
		case 'delegate_task':
			return 'delegate';
		case 'image_generate':
		case 'vision_analyze':
			return 'image';
		case 'cronjob':
		case 'cronjob_manage':
		case 'schedule_cronjob':
			return 'schedule';
		case 'browser_vault':
			return 'vault';
		case 'plan':
			return 'plan';
		default:
	}
	if (tool.includes('screenshot')) return 'image';
	if (tool.startsWith('browser_')) return 'browser';
	if (CONNECTOR.test(tool) || tool.includes('__')) return 'connector';
	if (!tool) {
		// no tool: guess from the title the way a person would read it
		const t = s.title.toLowerCase();
		if (/^(running|ran)\b|\bterminal\b|\bcommand\b/.test(t)) return 'command';
		if (/^(searching|searched)\b/.test(t)) return 'search';
		if (/screenshot/.test(t)) return 'image';
	}
	return 'other';
}

// ---- command and output ----

export interface TermLine {
	kind: 'cmd' | 'out';
	text: string;
}

const str = (v: unknown) => (typeof v === 'string' ? v : '');
const looksJson = (t: string) => /^\s*[{[]/.test(t);

/**
 * The terminal transcript of a command step: the command(s) the agent ran, then the output. JSON
 * arguments give the command and `result` the output; plain text (older sources) is read line by
 * line: "$ cmd" lines are commands, everything else is output.
 */
export function terminalLines(s: Pick<LiveStep, 'detail' | 'result' | 'live'>): TermLine[] {
	const out: TermLine[] = [];
	const a = looseArgs(s.detail);
	const cmd = str(a?.command) || str(a?.cmd) || str(a?.code) || str(a?.script);
	if (cmd) {
		for (const l of cmd.split('\n')) out.push({ kind: 'cmd', text: l });
	} else if (s.detail && !looksJson(s.detail)) {
		const lines = s.detail.split('\n');
		const hasPrompt = lines.some((l) => /^\s*\$\s/.test(l));
		for (const l of lines) {
			if (/^\s*\$\s/.test(l)) out.push({ kind: 'cmd', text: l.replace(/^\s*\$\s?/, '') });
			else out.push({ kind: hasPrompt ? 'out' : 'cmd', text: l });
		}
	}
	const res = s.result && !looksJson(s.result) ? s.result : resultText(s.result);
	// the final output wins; until it arrives, what the command has printed so far
	const shown = res || liveText(s.live);
	if (shown) for (const l of shown.replace(/\s+$/, '').split('\n')) out.push({ kind: 'out', text: l });
	return out;
}

/** live output as a terminal shows it: a carriage return (progress bars) rewrites its line */
export function liveText(live: string | undefined): string {
	if (!live) return '';
	return live
		.replace(/\r\n/g, '\n')
		.split('\n')
		.map((l) => {
			const parts = l.split('\r');
			for (let i = parts.length - 1; i >= 0; i--) if (parts[i]) return parts[i]!;
			return '';
		})
		.join('\n');
}

/** A JSON result ({"output": "...", "exit_code": 0}) reads as its output text; anything else as is. */
export function resultText(result: string | undefined): string {
	if (!result?.trim()) return '';
	if (!looksJson(result)) return result;
	const r = looseArgs(result);
	const v = str(r?.output) || str(r?.stdout) || str(r?.content) || str(r?.text) || str(r?.error) || str(r?.message);
	return v || result;
}

/** exit code of a finished command when its result says so */
export function exitCode(result: string | undefined): number | null {
	if (!result) return null;
	const r = looksJson(result) ? looseArgs(result) : null;
	const v = r?.exit_code ?? r?.exitCode ?? r?.returncode;
	if (typeof v === 'number') return v;
	const m = /\bexit(?:ed)?(?: with)?(?: code| status)?[: ]\s*(-?\d+)\b/i.exec(result);
	return m ? Number(m[1]) : null;
}

// ---- files and diffs ----

export interface FileTouch {
	path: string;
	action: 'read' | 'written';
	/** line count when known ("Wrote src/a.ts (212 lines)", or the content argument) */
	lines?: number;
	added?: number;
	removed?: number;
	bytes?: number;
}

const baseName = (p: string) => p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ?? p;
export { baseName };

const countLines = (t: string) => (t ? t.replace(/\n$/, '').split('\n').length : 0);

/** +/- line counts of a unified diff or V4A patch (file headers are not counted) */
export function diffStats(text: string): { added: number; removed: number } {
	let added = 0;
	let removed = 0;
	for (const l of text.split('\n')) {
		if (l.startsWith('+++') || l.startsWith('---') || l.startsWith('***')) continue;
		if (l.startsWith('+')) added++;
		else if (l.startsWith('-')) removed++;
	}
	return { added, removed };
}

export interface DiffLine {
	kind: 'add' | 'del' | 'meta' | 'ctx';
	text: string;
}

/** The change an edit step made as diff lines (from a patch, or old_string / new_string); null when not known. */
export function editDiff(s: Pick<LiveStep, 'detail'>, max = 200): DiffLine[] | null {
	const a = looseArgs(s.detail);
	let raw = '';
	const patch = str(a?.patch) || str(a?.diff);
	if (patch) raw = patch;
	else if (str(a?.old_string) || str(a?.new_string) || str(a?.old) || str(a?.new)) {
		const o = str(a?.old_string) || str(a?.old);
		const n = str(a?.new_string) || str(a?.new);
		raw = [...(o ? o.split('\n').map((l) => `-${l}`) : []), ...(n ? n.split('\n').map((l) => `+${l}`) : [])].join('\n');
	} else if (s.detail && !looksJson(s.detail) && /^(\*\*\* |@@|[+-]{3} )/m.test(s.detail)) raw = s.detail;
	if (!raw) return null;
	return raw
		.split('\n')
		.slice(0, max)
		.map((l): DiffLine => {
			if (l.startsWith('+++') || l.startsWith('---') || l.startsWith('***') || l.startsWith('@@')) return { kind: 'meta', text: l };
			if (l.startsWith('+')) return { kind: 'add', text: l };
			if (l.startsWith('-')) return { kind: 'del', text: l };
			return { kind: 'ctx', text: l };
		});
}

/** every file a step reads or writes, with sizes and diff counts when the arguments or result say so */
export function fileTouches(s: Pick<LiveStep, 'tool' | 'title' | 'detail' | 'result'>): FileTouch[] {
	const kind = classifyStep(s);
	if (kind !== 'file-read' && kind !== 'file-write' && kind !== 'file-edit') return [];
	const action: FileTouch['action'] = kind === 'file-read' ? 'read' : 'written';
	const a = looseArgs(s.detail);
	const out: FileTouch[] = [];
	const add = (t: FileTouch) => {
		if (t.path && !out.some((x) => x.path === t.path)) out.push(t);
	};
	const p = str(a?.path) || str(a?.file_path) || str(a?.filename);
	const patchText = str(a?.patch) || str(a?.diff);
	if (p) {
		const t: FileTouch = { path: p, action };
		const content = str(a?.content) || str(a?.text);
		if (content) {
			t.lines = countLines(content);
			t.bytes = content.length;
		}
		const diff = patchText ? diffStats(patchText) : a?.old_string !== undefined || a?.new_string !== undefined ? { added: countLines(str(a?.new_string)), removed: countLines(str(a?.old_string)) } : null;
		if (diff) {
			t.added = diff.added;
			t.removed = diff.removed;
		}
		add(t);
	}
	// V4A patch: one or more "*** Update File: path" headers
	const src = patchText || (s.detail && !a ? s.detail : '');
	for (const m of src.matchAll(/\*\*\* (?:Update|Add|Delete) File:\s*([^\n\\"]+)/g)) {
		const t: FileTouch = { path: m[1]!.trim(), action: 'written' };
		if (out.length === 0 && patchText) Object.assign(t, diffStats(patchText));
		add(t);
	}
	// plain text from older sources: "Wrote src/a.ts (212 lines), src/b.ts (64 lines)"
	if (!out.length) {
		const text = [s.detail && !looksJson(s.detail) ? s.detail : '', s.result && !looksJson(s.result) ? s.result : ''].join('\n');
		for (const seg of text.matchAll(/\b(?:Wrote|Created|Edited|Updated|Opened|Read|Saved)\s+([^\n]+)/g)) {
			for (const m of seg[1]!.matchAll(/([^\s,()]+\.[A-Za-z0-9]+)(?:\s*\((\d+)\s+lines?\))?/g)) {
				add({ path: m[1]!, action, ...(m[2] ? { lines: Number(m[2]) } : {}) });
			}
		}
	}
	if (!out.length) {
		const first = (s.detail ?? '').split('\n', 1)[0]!.trim();
		if (first && !looksJson(first) && /^[^\s]+\.[A-Za-z0-9]+$/.test(first)) add({ path: first, action });
	}
	if (out.length === 1 && out[0]!.lines === undefined) {
		const m = /\b(\d+)\s+lines?\b/.exec(s.result ?? '');
		if (m) out[0]!.lines = Number(m[1]);
	}
	return out;
}

/** short stat text: "+12 −3", "212 lines", "1.4 KB" or "" */
export function touchStat(t: FileTouch): string {
	if (t.added !== undefined || t.removed !== undefined) return `+${t.added ?? 0} −${t.removed ?? 0}`;
	if (t.lines !== undefined) return `${t.lines} ${t.lines === 1 ? 'line' : 'lines'}`;
	if (t.bytes !== undefined) return t.bytes < 1024 ? `${t.bytes} B` : `${(t.bytes / 1024).toFixed(1)} KB`;
	return '';
}

export interface TouchedFile extends FileTouch {
	name: string;
	/** the hub's record when the file was uploaded (download, preview, image) */
	info?: FileInfo;
}

/**
 * The "Files touched" strip: every file the steps read or wrote, merged with the hub's file records
 * (matched by name) and with `agentFiles` (the helper's own list). A written file wins over a read.
 */
export function touchedFiles(steps: readonly LiveStep[], known: readonly FileInfo[] = [], agentFiles: readonly AgentFile[] = []): TouchedFile[] {
	const map = new Map<string, TouchedFile>();
	const put = (t: FileTouch, info?: FileInfo) => {
		const key = baseName(t.path);
		const cur = map.get(key);
		const merged: TouchedFile = { ...(cur ?? { name: key }), ...t, name: key, action: cur?.action === 'written' || t.action === 'written' ? 'written' : 'read' };
		const i = info ?? cur?.info;
		if (i) merged.info = i;
		map.set(key, merged);
	};
	for (const s of steps) if (s.state !== 'error') for (const t of fileTouches(s)) put(t);
	for (const f of agentFiles) put({ path: f.path, action: f.action });
	for (const f of known) {
		const hit = map.get(f.name);
		if (hit) hit.info = f;
		else put({ path: f.name, action: 'written' }, f);
	}
	return [...map.values()].sort((x, y) => Number(y.action === 'written') - Number(x.action === 'written'));
}

// ---- images / screenshots ----

export const isImageInfo = (f: Pick<FileInfo, 'name' | 'mime'>) => /^image\/(png|jpe?g|gif|webp|svg\+xml)/.test(f.mime) || /\.(png|jpe?g|gif|webp|svg)$/i.test(f.name);

/** steps that produce a picture (screenshot, generated image, page vision) */
export function makesImage(s: Pick<LiveStep, 'tool' | 'title'>): boolean {
	const tool = (s.tool ?? '').toLowerCase();
	return tool === 'image_generate' || tool === 'browser_vision' || tool === 'browser_get_images' || tool.includes('screenshot') || (!tool && /screenshot/i.test(s.title));
}

/**
 * Put each image the agent produced under the finished picture-making step it most likely came from
 * (oldest image to oldest such step: the hub's file event carries no step id). Images left over, or
 * those of a run with no such step, go to `rest` and show at the end of the timeline.
 */
export function assignImages<T extends { created_at: string | number }>(steps: readonly LiveStep[], images: readonly T[]): { byStep: Record<string, T[]>; rest: T[] } {
	const at = (v: string | number) => (typeof v === 'number' ? v : Date.parse(v) || 0);
	const sorted = [...images].sort((x, y) => at(x.created_at) - at(y.created_at));
	const slots = steps.filter((s) => s.state === 'done' && makesImage(s));
	const byStep: Record<string, T[]> = {};
	slots.forEach((s, i) => {
		const img = sorted[i];
		if (img) byStep[s.step_id] = [img];
	});
	return { byStep, rest: sorted.slice(slots.length) };
}

// ---- the "Now" line ----

export function nowText(steps: readonly LiveStep[], status: LiveStatus): string {
	if (status === 'waiting') return 'Waiting for you';
	if (status === 'paused') return 'Paused';
	if (status === 'queued') return 'Queued, starting soon';
	if (status === 'done') return 'Finished';
	if (status === 'failed') return 'Failed';
	if (status === 'stopped') return 'Stopped';
	const cur = [...steps].reverse().find((s) => s.state === 'running');
	if (!cur) return steps.length ? 'Thinking about the next step…' : 'Starting…';
	const v = stepView(cur);
	if (v) return v.sub ? `${v.label}: ${v.sub}` : v.label;
	return cur.title || 'Working…';
}

/** the step's own one-line label (what the agent is doing / did), plus its argument */
export function stepLine(s: LiveStep): { label: string; sub: string; note: string } {
	const v = stepView(s);
	if (v) return { label: v.label, sub: v.sub, note: v.note ?? '' };
	return { label: s.title || 'Step', sub: '', note: '' };
}

/** the command of a command step in one line (for the row), "" when unknown */
export function commandLine(s: Pick<LiveStep, 'detail'>): string {
	const first = terminalLines({ detail: s.detail, result: undefined }).find((l) => l.kind === 'cmd' && l.text.trim());
	return first ? first.text.trim() : '';
}

// ---- auto-follow ----

export interface ScrollMetrics {
	scrollTop: number;
	clientHeight: number;
	scrollHeight: number;
}

/** how close to the bottom still counts as "at the bottom" (px) */
export const FOLLOW_SLACK = 48;

export function atBottom(m: ScrollMetrics, slack = FOLLOW_SLACK): boolean {
	return m.scrollHeight - m.scrollTop - m.clientHeight <= slack;
}

/**
 * Whether the view should keep following the newest content after a scroll event. Reaching the
 * bottom (again) turns following on; moving up by the user's hand turns it off; any other event
 * (content grew, layout changed, no real movement) keeps what it was.
 */
export function nextFollow(prev: boolean, m: ScrollMetrics, lastTop: number, slack = FOLLOW_SLACK): boolean {
	if (atBottom(m, slack)) return true;
	if (m.scrollTop < lastTop - 1) return false;
	return prev;
}

// ---- raw input / output boxes ----

/** JSON arguments indented for reading; text that is not valid JSON (cut at 2 KB, or plain) is left as it is */
export function prettyJson(text: string): string {
	if (!looksJson(text)) return text;
	try {
		return JSON.stringify(JSON.parse(text), null, 2);
	} catch {
		return text;
	}
}

/** steps whose raw arguments are never shown (they can hold secrets): vault logins and typed text */
export function hidesInput(s: Pick<LiveStep, 'tool'>): boolean {
	const tool = (s.tool ?? '').toLowerCase();
	return tool === 'browser_vault' || tool === 'browser_type' || tool === 'approval';
}
