<script lang="ts">
	// /chat/new: a fresh thread with the default bot.
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { settingsSafeRedirect } from '$lib/state/settings.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	const go = settingsSafeRedirect();
	$effect(() => {
		if (!bots.loaded) return;
		void go(`${botHref(bots.default?.id ?? 'default')}/new`);
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
