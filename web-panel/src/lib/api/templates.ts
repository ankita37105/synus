// Bot templates (`synus.bot/v1`): types and REST wrappers. Contract: docs/specs/BOT-TEMPLATES.md.
import { request } from './client';
import type { BotLook } from '$lib/bots/types';

export const TEMPLATE_FORMAT = 'synus.bot/v1';

export type MemoryKind = 'fact' | 'decision' | 'preference' | 'note';

export interface ManifestMemory {
	kind: MemoryKind;
	text: string;
}
export interface ManifestRoutine {
	name: string;
	prompt: string;
	/** 5-field cron */
	cron: string;
	/** human text, e.g. "Weekdays at 8:00" */
	when: string;
	quiet: boolean;
}
export interface Manifest {
	format: typeof TEMPLATE_FORMAT;
	slug?: string;
	name: string;
	label?: string;
	description?: string;
	category?: string;
	author?: string;
	look: BotLook;
	instructions: string;
	memories?: ManifestMemory[];
	skills?: string[];
	/** connector catalog ids */
	connectors?: string[];
	routines?: ManifestRoutine[];
}

export interface Finding {
	/** "instructions" | "memories[3]" | "routines[0].prompt" ... */
	field: string;
	reason: string;
}

export interface SavedTemplateView {
	id: string;
	bot_id: string;
	name: string;
	link_id: string | null;
	url: string | null;
	manifest: Manifest;
	created_at: string;
	updated_at: string;
}

export type TemplateSourceKind = 'gallery' | 'link' | 'file' | 'chat';

export interface ReviewConnector {
	id: string;
	name: string;
	connected: boolean;
	known: boolean;
}
export interface Review {
	manifest: Manifest;
	source: TemplateSourceKind;
	connectors: ReviewConnector[];
	unknown_skills: string[];
	stripped: Finding[];
	warnings: string[];
}

/** Same shape as GET /api/bots/{id}; only the fields this feature reads are typed. */
export interface BotView {
	id: string;
	name: string;
	label?: string;
	look: BotLook;
	[k: string]: unknown;
}
export interface InstalledRoutine {
	name: string;
	cron: string;
	when: string;
	enabled: false;
	created: boolean;
}
export interface InstallResult extends Review {
	bot: BotView;
	install_id: string;
	memories_added: number;
	routines: InstalledRoutine[];
	missing_connectors: { id: string; name: string }[];
}

export interface ExportOptions {
	memory_ids?: string[];
	skills?: string[];
	connectors?: string[];
	routines?: boolean;
	description?: string;
	category?: string;
}
export interface ExportResult {
	template: SavedTemplateView;
	stripped: Finding[];
}

/** What to preview / install: a gallery slug, a share link id, or a manifest (file or chat). */
export type TemplateSource =
	| { slug: string }
	| { link_id: string }
	| { manifest: Manifest; source?: 'file' | 'chat' };

export interface ProposeAnswers {
	job: string;
	when?: string;
	apps?: string[];
	name?: string;
}
export interface Proposal {
	manifest: Manifest;
	based_on?: string;
}

const enc = encodeURIComponent;

export const templatesApi = {
	gallery: async (): Promise<Manifest[]> => (await request<{ templates: Manifest[] }>('/api/templates/gallery')).templates ?? [],
	exportBot: (botId: string, opts: ExportOptions = {}) =>
		request<ExportResult>(`/api/bots/${enc(botId)}/template`, { method: 'POST', body: opts }),
	listTemplates: async (): Promise<SavedTemplateView[]> =>
		(await request<{ templates: SavedTemplateView[] }>('/api/templates')).templates ?? [],
	getTemplate: (id: string) => request<SavedTemplateView>(`/api/templates/${enc(id)}`),
	deleteTemplate: (id: string) => request<void>(`/api/templates/${enc(id)}`, { method: 'DELETE' }),
	createLink: (id: string) => request<{ link_id: string; url: string }>(`/api/templates/${enc(id)}/link`, { method: 'POST' }),
	revokeLink: (id: string) => request<void>(`/api/templates/${enc(id)}/link`, { method: 'DELETE' }),
	preview: (src: TemplateSource) => request<Review>('/api/templates/preview', { method: 'POST', body: src }),
	install: (src: TemplateSource, name?: string) =>
		request<InstallResult>('/api/templates/install', { method: 'POST', body: name ? { ...src, name } : src }),
	propose: (answers: ProposeAnswers) => request<Proposal>('/api/templates/propose', { method: 'POST', body: answers }),
	/** public, no session needed; 404 when the link was revoked */
	publicTemplate: (link: string) =>
		request<{ manifest: Manifest; updated_at: string }>(`/api/t/${enc(link)}`, { anonymous: true })
};

/** Findings the hub returns with a 422 `secret_found` (ApiError.data.findings). */
export function secretFindings(e: unknown): Finding[] {
	const data = (e as { data?: { findings?: unknown } } | null)?.data;
	const f = data?.findings;
	return Array.isArray(f) ? (f as Finding[]) : [];
}
