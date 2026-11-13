// The emailed "cancel this recovery" link is <hub>/settings/vault?cancel_recovery=ID&token=...
// Pure parsing helpers plus a one-shot consumer used by the vault store.
export const CANCEL_ID_PARAM = 'cancel_recovery';
export const CANCEL_TOKEN_PARAM = 'token';

/** {id, token} when both parameters are present and non-empty. `search` may start with "?". */
export function parseCancelParams(search: string): { id: string; token: string } | null {
	const q = new URLSearchParams(search);
	const id = (q.get(CANCEL_ID_PARAM) ?? '').trim();
	const token = (q.get(CANCEL_TOKEN_PARAM) ?? '').trim();
	return id && token ? { id, token } : null;
}

/** path + query + hash without the two cancel parameters; everything else is kept. */
export function stripCancelParams(url: string): string {
	const u = new URL(url, 'http://x.invalid');
	u.searchParams.delete(CANCEL_ID_PARAM);
	u.searchParams.delete(CANCEL_TOKEN_PARAM);
	return `${u.pathname}${u.search}${u.hash}`;
}
