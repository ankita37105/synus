import { redirect } from '@sveltejs/kit';
import { api } from '$lib/api';
import { chatUrl, withQuery } from '$lib/state/redirects';

// Old chat links: /chat/<id> -> /b/<bot> (main chat) or /b/<bot>/t/<id> (see ../+page.ts).
export async function load({ url, params }) {
	let target = '';
	try {
		const [{ bots }, threads] = await Promise.all([api.bots(), api.threads()]);
		const def = bots.find((x) => x.is_default) ?? bots[0] ?? null;
		const thread = threads.find((t) => t.id === params.id);
		if (def) target = chatUrl(params.id, thread, (t) => bots.find((b) => b.id === t.bot_id) ?? def, def);
	} catch {
		/* fall back to the page */
	}
	if (target) redirect(307, withQuery(target, url));
	return {};
}
