import { redirect } from '@sveltejs/kit';

export function load({ params }: { params: { id: string } }) {
	redirect(307, `/servers/${encodeURIComponent(params.id)}/agent/skills`);
}
