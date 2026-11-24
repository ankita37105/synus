<script lang="ts">
	// /chat lands on the default bot's main chat; /chat?project=<id> starts a thread in that project.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { withQuery } from '$lib/state/redirects';
	import Spinner from '$lib/components/Spinner.svelte';

	$effect(() => {
		if (!bots.loaded) return;
		const base = botHref(bots.default?.id ?? 'default');
		const project = page.url.searchParams.get('project');
		void goto(withQuery(project ? `${base}/new` : base, page.url), { replaceState: true });
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
