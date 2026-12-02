// Phase 4 hub endpoints: a bot's rules + reviewer, per-bot connector access, the reviewer's log and
// audio transcription. Every shape the hub sends is mapped here (and nowhere else), so a changed
// field name is a one-file fix.
import { request } from './client';
import type {
	BotConnector,
	BotReview,
	BotRules,
	ConnectorAccess,
	ReviewSource,
	ReviewVerdict,
	ReviewerMode
} from './types';

const REVIEWERS: ReviewerMode[] = ['off', 'review', 'strict'];
const ACCESS: ConnectorAccess[] = ['off', 'read', 'write'];
const VERDICTS: ReviewVerdict[] = ['approve', 'deny', 'escalate'];
const SOURCES: ReviewSource[] = ['block_list', 'allow_list', 'connector_access', 'reviewer', 'cache', 'user'];

const strs = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
const num = (v: unknown): number => {
	if (typeof v === 'number') return v;
	const t = typeof v === 'string' ? Date.parse(v) : NaN;
	return Number.isNaN(t) ? 0 : t;
};

export function adaptRules(raw: unknown): BotRules {
	const r = (raw ?? {}) as Record<string, unknown>;
	return {
		rules: typeof r.rules === 'string' ? r.rules : '',
		allow: strs(r.allow),
		block: strs(r.block),
		reviewer: REVIEWERS.includes(r.reviewer as ReviewerMode) ? (r.reviewer as ReviewerMode) : 'off'
	};
}

export function adaptBotConnector(raw: unknown): BotConnector {
	const r = (raw ?? {}) as Record<string, unknown>;
	const id = String(r.connector_id ?? r.id ?? '');
	return {
		connector_id: id,
		name: String(r.name ?? r.label ?? r.type ?? id),
		type: String(r.type ?? ''),
		access: ACCESS.includes(r.access as ConnectorAccess) ? (r.access as ConnectorAccess) : 'off'
	};
}

export function adaptReview(raw: unknown): BotReview {
	const r = (raw ?? {}) as Record<string, unknown>;
	return {
		id: String(r.id ?? ''),
		tool: String(r.tool ?? ''),
		summary: String(r.summary ?? ''),
		verdict: VERDICTS.includes(r.verdict as ReviewVerdict) ? (r.verdict as ReviewVerdict) : 'escalate',
		source: SOURCES.includes(r.source as ReviewSource) ? (r.source as ReviewSource) : 'reviewer',
		reason: String(r.reason ?? ''),
		...(r.model ? { model: String(r.model) } : {}),
		bypass: r.bypass === true,
		where: r.where === 'node' ? 'node' : 'hub',
		...(r.task_id ? { task_id: String(r.task_id) } : {}),
		...(r.thread_id ? { thread_id: String(r.thread_id) } : {}),
		created_at: num(r.created_at)
	};
}

const bot = (id: string) => `/api/bots/${encodeURIComponent(id)}`;

export const botControlsApi = {
	botRules: async (botId: string): Promise<BotRules> => adaptRules(await request(`${bot(botId)}/rules`)),
	saveBotRules: async (botId: string, r: BotRules): Promise<BotRules> =>
		adaptRules(
			await request(`${bot(botId)}/rules`, {
				method: 'PUT',
				body: { rules: r.rules, allow: r.allow, block: r.block, reviewer: r.reviewer }
			})
		),
	botConnectors: async (botId: string): Promise<BotConnector[]> => {
		const r = await request<unknown>(`${bot(botId)}/connectors`);
		const list = Array.isArray(r) ? r : ((r as { connectors?: unknown[] } | null)?.connectors ?? []);
		return list.map(adaptBotConnector);
	},
	setBotConnectorAccess: (botId: string, connectorId: string, access: ConnectorAccess) =>
		request<void>(`${bot(botId)}/connectors/${encodeURIComponent(connectorId)}`, { method: 'PUT', body: { access } }),
	/** newest first; pass the last row's created_at as `before` for the next page */
	botReviews: async (botId: string, opts: { before?: number; limit?: number } = {}): Promise<BotReview[]> => {
		const p = new URLSearchParams();
		if (opts.before && opts.before > 0) p.set('before', String(Math.floor(opts.before)));
		if (opts.limit && opts.limit > 0) p.set('limit', String(Math.floor(opts.limit)));
		const qs = p.toString();
		const r = await request<unknown>(`${bot(botId)}/reviews${qs ? `?${qs}` : ''}`);
		const list = Array.isArray(r) ? r : ((r as { reviews?: unknown[] } | null)?.reviews ?? []);
		return list.map(adaptReview);
	},
	/** id and name of every bot, for pickers (GET /api/bots) */
	botNames: async (): Promise<{ id: string; name: string }[]> => {
		const r = await request<{ bots?: { id?: unknown; name?: unknown }[] }>('/api/bots');
		return (r?.bots ?? []).filter((b) => b?.id).map((b) => ({ id: String(b.id), name: String(b.name ?? b.id) }));
	},
	/** a model-written first draft of a bot from its goal (POST /api/bots/draft); rejects when the hub cannot (503) */
	draftBot: async (
		goal: string,
		signal?: AbortSignal
	): Promise<{ name: string; label: string; instructions: string; shape: string; color: number }> => {
		const r = await request<{ name?: unknown; label?: unknown; instructions?: unknown; shape?: unknown; color?: unknown }>(
			'/api/bots/draft',
			{ method: 'POST', body: { goal }, signal }
		);
		return {
			name: String(r?.name ?? ''),
			label: String(r?.label ?? ''),
			instructions: String(r?.instructions ?? ''),
			shape: String(r?.shape ?? ''),
			color: Number(r?.color)
		};
	},
	/** speech to text; the hub needs an OpenAI or Groq key (its 400 message says so) */
	transcribe: async (audio: Blob, filename = 'voice.webm'): Promise<string> => {
		const form = new FormData();
		form.append('audio', audio, filename);
		const r = await request<{ text?: string }>('/api/transcribe', { method: 'POST', form });
		return typeof r?.text === 'string' ? r.text : '';
	}
};

// ---- wording for the lists ----
export const SOURCE_TEXT: Record<ReviewSource, string> = {
	block_list: 'your block list',
	allow_list: 'your allow list',
	connector_access: 'connector access',
	reviewer: 'the reviewer',
	cache: 'an earlier decision',
	user: 'you'
};
export const VERDICT_TEXT: Record<ReviewVerdict, string> = {
	approve: 'Approved',
	deny: 'Blocked',
	escalate: 'Asked you'
};
export const ACCESS_LABEL: Record<ConnectorAccess, string> = { off: 'Off', read: 'Read', write: 'Write' };

/** validate before the PUT (same limits as the hub) so the form can say what is wrong */
export function validateRules(r: BotRules): string | null {
	if (r.rules.length > 4000) return 'Rules can be at most 4,000 characters.';
	for (const [name, list] of [['allow list', r.allow], ['block list', r.block]] as const) {
		if (list.length > 50) return `The ${name} can hold at most 50 entries.`;
		if (list.some((x) => x.length > 200)) return `Each ${name} entry can be at most 200 characters.`;
	}
	return null;
}
