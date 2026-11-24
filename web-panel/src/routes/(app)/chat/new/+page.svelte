<script lang="ts">
	// /chat/new: a fresh thread with the default bot.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { withQuery } from '$lib/state/redirects';
	import Spinner from '$lib/components/Spinner.svelte';

	$effect(() => {
		if (!bots.loaded) return;
		void goto(withQuery(`${botHref(bots.default?.id ?? 'default')}/new`, page.url), { replaceState: true });
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
