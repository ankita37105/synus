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

export type TemplateVisibility = 'private' | 'team' | 'link';
/** One account a template is shared with ("Team" = an allow-list of account emails; Synus has no orgs). */
export interface TemplateShare {
	/** The normalized email the owner typed; also the key for removeShare. The hub never says whether an account exists. */
	email: string;
	created_at: string;
}
/** A template a teammate shared with the signed-in account. */
export interface SharedTemplateView {
	id: string;
	name: string;
	owner_name: string;
	manifest: Manifest;
	updated_at: string;
}

export interface SavedTemplateView {
	id: string;
	bot_id: string;
	name: string;
	link_id: string | null;
	url: string | null;
	/** older hubs omit these: treat missing as private / [] */
	visibility?: TemplateVisibility;
	shared_with?: TemplateShare[];
	manifest: Manifest;
	created_at: string;
	updated_at: string;
}

export type TemplateSourceKind = 'gallery' | 'link' | 'team' | 'file' | 'chat';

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
	| { shared_id: string }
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

// ---- setup packs (`synus.pack/v1`): folders + bots installed together. Contract: docs/specs/BOT-TEMPLATES.md ----

export const PACK_FORMAT = 'synus.pack/v1';

/** One bot of a pack: a gallery starter id (`template`) or an inline manifest (`bot`). A resolved pack has `bot` for both. */
export interface PackBot {
	/** a folder name from `folders`; "" or missing = no folder */
	folder?: string;
	template?: string;
	bot?: Manifest;
}
export interface Pack {
	format: typeof PACK_FORMAT;
	slug?: string;
	name: string;
	description?: string;
	author?: string;
	folders: { name: string }[];
	bots: PackBot[];
}

export interface PackBotReview extends Review {
	folder: string;
	/** gallery id when the bot came from the gallery */
	template?: string;
}
export interface PackReview {
	pack: Pack;
	source: TemplateSourceKind;
	folders: { name: string; /** a folder with this name exists and is reused */ exists: boolean }[];
	bots: PackBotReview[];
	/** every connector the bots ask for, once each */
	connectors: ReviewConnector[];
	/** how many routines would be added (all of them off) */
	routines: number;
	stripped: Finding[];
	warnings: string[];
}
export interface PackInstalledBot {
	folder: string;
	folder_id: string;
	bot: BotView;
	install_id: string;
	memories_added: number;
	routines: InstalledRoutine[];
	missing_connectors: { id: string; name: string }[];
}
export interface PackInstallResult {
	pack: Pack;
	folders: { id: string; name: string; created: boolean }[];
	bots: PackInstalledBot[];
	missing_connectors: { id: string; name: string }[];
	warnings: string[];
}

/** What to preview / install: a gallery pack slug or a pack file. */
export type PackSource = { slug: string } | { manifest: Pack };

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
	/** Templates teammates shared with me (Team). An older hub answers 404/501: callers treat that as none. */
	sharedWithMe: async (): Promise<SharedTemplateView[]> =>
		(await request<{ templates: SharedTemplateView[] }>('/api/templates/shared')).templates ?? [],
	/** Exclusive: team = only these accounts (emails of existing accounts), link = public link, private = nobody. */
	setVisibility: (id: string, visibility: TemplateVisibility, emails: string[] = []) =>
		request<{ template: SavedTemplateView }>(`/api/templates/${enc(id)}/visibility`, {
			method: 'PUT',
			body: { visibility, ...(visibility === 'team' ? { emails } : {}) }
		}),
	addShare: (id: string, email: string) =>
		request<{ template: SavedTemplateView }>(`/api/templates/${enc(id)}/shares`, { method: 'POST', body: { email } }),
	removeShare: (id: string, email: string) =>
		request<{ template: SavedTemplateView }>(`/api/templates/${enc(id)}/shares/${enc(email)}`, { method: 'DELETE' }),
	preview: (src: TemplateSource) => request<Review>('/api/templates/preview', { method: 'POST', body: src }),
	install: (src: TemplateSource, name?: string) =>
		request<InstallResult>('/api/templates/install', { method: 'POST', body: name ? { ...src, name } : src }),
	propose: (answers: ProposeAnswers) => request<Proposal>('/api/templates/propose', { method: 'POST', body: answers }),
	packs: async (): Promise<Pack[]> => (await request<{ packs: Pack[] }>('/api/templates/packs')).packs ?? [],
	previewPack: (src: PackSource) => request<PackReview>('/api/templates/packs/preview', { method: 'POST', body: src }),
	/** 500 `pack_install_failed` carries `data.failed_bot` and `data.created` (what was made before it stopped) */
	installPack: (src: PackSource) => request<PackInstallResult>('/api/templates/packs/install', { method: 'POST', body: src }),
	exportFolder: (folderId: string) =>
		request<{ pack: Pack; stripped: Finding[] }>(`/api/bot-folders/${enc(folderId)}/pack`, { method: 'POST' }),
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
