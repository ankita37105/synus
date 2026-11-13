import { redirect } from '@sveltejs/kit';
import { redirectTarget } from '$lib/state/settings-url';

// The old settings page now lives in the Settings overlay: open it on the same section.
export function load({ url }) {
	redirect(307, redirectTarget(url, 'permissions'));
}
