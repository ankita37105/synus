// Pure helpers for the Connectors UI (kept out of components so they can be unit-tested).
import type { CatalogEntry, CatalogKind, Connector } from '$lib/api/types';

export const KIND_LABEL: Record<CatalogKind, string> = {
	remote_oauth: 'Sign in',
	remote_key: 'API key',
	node_local: 'Runs on your server'
};

export function kindLabel(kind: string): string {
	return KIND_LABEL[kind as CatalogKind] ?? kind;
}

export function categoriesOf(list: CatalogEntry[]): string[] {
	return [...new Set(list.map((c) => c.category).filter(Boolean))].sort((a, b) => a.localeCompare(b));
}

/** Search matches name, description, category, id and aliases; category '' means all. */
export function filterCatalog(list: CatalogEntry[], query: string, category: string): CatalogEntry[] {
	const q = query.trim().toLowerCase();
	return list.filter((c) => {
		if (category && c.category !== category) return false;
		if (!q) return true;
		return [c.name, c.description, c.category, c.id, ...(c.aliases ?? [])].some((t) => t.toLowerCase().includes(q));
	});
}

/** Up to two letters for the monogram shown when a connector has no icon. */
export function monogram(name: string): string {
	const words = name.trim().split(/[\s\-_/.]+/).filter(Boolean);
	const letters = words.length > 1 ? (words[0]![0]! + words[1]![0]!) : (words[0] ?? '?').slice(0, 2);
	return letters.toUpperCase();
}

/** Icons are remote; only https is rendered. */
export function safeIconUrl(raw: string | undefined): string | null {
	if (!raw) return null;
	try {
		return new URL(raw).protocol === 'https:' ? raw : null;
	} catch {
		return null;
	}
}

/** Where an OAuth redirect may send the browser: https, or a path on this origin (mock mode). */
export function safeAuthUrl(raw: string): string | null {
	if (raw.startsWith('/') && !raw.startsWith('//')) return raw;
	try {
		return new URL(raw).protocol === 'https:' ? raw : null;
	} catch {
		return null;
	}
}

/** Remote MCP servers must be https (localhost excluded: the hub reaches them, not the browser). */
export function validateMcpUrl(raw: string): string | null {
	const v = raw.trim();
	if (!v) return 'Enter the server URL.';
	let u: URL;
	try {
		u = new URL(v);
	} catch {
		return 'That does not look like a URL.';
	}
	if (u.protocol !== 'https:') return 'Use an https:// URL.';
	if (u.username || u.password) return 'Put credentials in the key field, not in the URL.';
	return null;
}

export function toolCount(c: Connector): number | null {
	if (typeof c.tool_count === 'number') return c.tool_count;
	if (Array.isArray(c.tools)) return c.tools.length;
	return null;
}

const TYPE_NAME: Record<string, string> = { google: 'Google', github: 'GitHub', mcp: 'MCP server' };
export const typeName = (t: string) => TYPE_NAME[t] ?? t;

/** The messages the OAuth callback redirect can carry as ?error=<code>. */
export function oauthErrorMessage(code: string): string {
	switch (code) {
		case 'access_denied':
			return 'You cancelled the sign-in, so nothing was connected.';
		case 'state_mismatch':
		case 'invalid_state':
			return 'That sign-in link expired. Please try connecting again.';
		case 'session_mismatch':
			return 'Finish signing in in the same browser you started from. Please try again.';
		case 'issuer_mismatch':
			return "This app's sign-in server didn't match, so the connection was refused for safety.";
		case 'not_configured':
			return 'This connector is not configured on this Synus yet.';
		default:
			return 'Could not connect. Please try again.';
	}
}

/** Prettify a scope such as "gmail.send" or the full Google URL into words. */
export function scopeLabel(scope: string): string {
	const last = scope.split('/').pop() ?? scope;
	return last.replace(/[._:-]+/g, ' ').trim() || scope;
}

/** Placeholder names in an mcp_url such as https://<subdomain>.example.com/{tenant}/mcp, in order, without brackets. */
export function urlPlaceholders(entry: Pick<CatalogEntry, 'mcp_url' | 'url_template'>): string[] {
	if (!entry.url_template || !entry.mcp_url) return [];
	const out: string[] = [];
	for (const m of entry.mcp_url.matchAll(/<([^<>\s]+)>|\{([^{}\s]+)\}/g)) {
		const name = (m[1] ?? m[2])!;
		if (!out.includes(name)) out.push(name);
	}
	return out;
}

/** "kibana_host" -> "Kibana host", "your-n8n-host" -> "Your n8n host", "MAKE_ZONE" -> "Make zone". */
export function placeholderLabel(name: string): string {
	const words = name.replace(/[_-]+/g, ' ').trim();
	const t = words === words.toUpperCase() ? words.toLowerCase() : words;
	return t.charAt(0).toUpperCase() + t.slice(1);
}

/** One placeholder value: no spaces or brackets; a host or an id. Returns an error text or null. */
export function validatePlaceholder(label: string, value: string): string | null {
	const v = value.trim();
	if (!v) return `Enter your ${label.toLowerCase()}.`;
	if (/[\s<>{}\\]/.test(v) || v.length > 200) return `That does not look like a valid ${label.toLowerCase()}.`;
	if (/^[a-z][a-z0-9+.-]*:\/\//i.test(v)) return 'Enter only the value, without https://.';
	return null;
}

/** True when connecting needs a dialog (an API key or placeholder values) rather than a direct sign-in. */
export function needsDialog(entry: CatalogEntry): boolean {
	return entry.kind === 'remote_key' || urlPlaceholders(entry).length > 0;
}
