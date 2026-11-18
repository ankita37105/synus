// Logic for the chat "login request" card (clarify with form === 'vault_login'). Kept free of framework
// imports so it can be unit-tested. The answer sent to the hub never contains a password or 2FA secret.

export interface FormFields {
	form?: string;
	origin?: string;
	suggested_label?: string;
}

/** True only for a clarify that asks for a vault login and names a website. */
export function isVaultLoginRequest(a: { kind?: string; form?: string; origin?: string } | null | undefined): boolean {
	return !!a && (a.kind === undefined || a.kind === 'clarify') && a.form === 'vault_login' && typeof a.origin === 'string' && a.origin.length > 0;
}

/** The exact text answered to the agent after the login was saved: item id and label only. */
export function loginAnswerText(itemId: string, label: string): string {
	return JSON.stringify({ vault_item_id: itemId, label });
}

export const SKIP_ANSWER = 'skip';

export function hostOfOrigin(origin: string): string {
	try {
		return new URL(origin).hostname;
	} catch {
		return origin;
	}
}

/** The agent's suggested name as plain text: URLs and angle brackets removed (a link-looking name could pass for a trusted site). */
export function cleanSuggestedLabel(s: string | undefined): string {
	return (s ?? '')
		.replace(/(?:[a-z][a-z0-9+.-]*:\/\/|www\.)\S*/gi, ' ')
		.replace(/[<>]/g, '')
		.replace(/\s+/g, ' ')
		.trim()
		.slice(0, 80);
}

/** Default name for the new item: the agent's suggestion (cleaned), else the website's host. */
export function defaultLoginLabel(f: FormFields): string {
	return cleanSuggestedLabel(f.suggested_label) || hostOfOrigin(f.origin ?? '');
}

// second-level suffixes where the registrable domain has three labels (co.uk, com.au ...); a short list is enough for display
const SLD = new Set(['co', 'com', 'org', 'net', 'gov', 'edu', 'ac']);

/** "mail.proton.me" -> { rest: "mail.", domain: "proton.me" }: the registrable domain is what the card shows in bold. */
export function splitHost(host: string): { rest: string; domain: string } {
	const h = host.toLowerCase();
	if (/^[\d.]+$/.test(h) || h.includes(':') || h === 'localhost') return { rest: '', domain: h };
	const parts = h.split('.');
	const sld = parts[parts.length - 2] ?? '';
	const n = parts.length > 2 && SLD.has(sld) && (parts[parts.length - 1] ?? '').length === 2 ? 3 : 2;
	if (parts.length <= n) return { rest: '', domain: h };
	return { rest: parts.slice(0, parts.length - n).join('.') + '.', domain: parts.slice(parts.length - n).join('.') };
}

/** Punycode (xn--) labels or non-ASCII characters: the site may be imitating another one. */
export function isLookalikeHost(host: string): boolean {
	return /(^|\.)xn--/i.test(host) || /[^\x00-\x7f]/.test(host);
}
