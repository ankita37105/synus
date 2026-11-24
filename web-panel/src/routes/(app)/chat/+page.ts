import { redirect } from '@sveltejs/kit';
import { api } from '$lib/api';
import { withQuery } from '$lib/state/redirects';

// /chat -> the default bot's main chat (/chat?project=<id> -> a new thread in that project).
// Resolved before anything renders so an open Settings overlay (?settings=) is never raced.
// Signed out or an older hub without bots: the page falls back to its client-side redirect.
export async function load({ url }) {
	let target = '';
	try {
		const { bots } = await api.bots();
		const b = bots.find((x) => x.is_default) ?? bots[0];
		if (b) target = `/b/${encodeURIComponent(b.id)}${url.searchParams.get('project') ? '/new' : ''}`;
	} catch {
		/* fall back to the page */
	}
	if (target) redirect(307, withQuery(target, url));
	return {};
}
