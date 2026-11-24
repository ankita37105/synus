import { redirect } from '@sveltejs/kit';
import { api } from '$lib/api';
import { withQuery } from '$lib/state/redirects';

// /chat/new -> a fresh thread with the default bot (see ../+page.ts).
export async function load({ url }) {
	let target = '';
	try {
		const { bots } = await api.bots();
		const b = bots.find((x) => x.is_default) ?? bots[0];
		if (b) target = `/b/${encodeURIComponent(b.id)}/new`;
	} catch {
		/* fall back to the page */
	}
	if (target) redirect(307, withQuery(target, url));
	return {};
}
