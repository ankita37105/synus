<script lang="ts">
	// /chat lands on the default bot's main chat; /chat?project=<id> starts a thread in that project.
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { settingsSafeRedirect } from '$lib/state/settings.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	const go = settingsSafeRedirect();
	$effect(() => {
		if (!bots.loaded) return;
		const base = botHref(bots.default?.id ?? 'default');
		const project = new URL(location.href).searchParams.get('project');
		void go(project ? `${base}/new` : base);
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
