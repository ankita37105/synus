<script lang="ts">
	// /chat lands on the default bot's main chat; /chat?project=<id> starts a thread in that project.
	import { afterNavigate } from '$app/navigation';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { settingsSafeRedirect } from '$lib/state/settings.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	const go = settingsSafeRedirect();
	// The redirect can be cancelled by another navigation to /chat (signup or onboarding finishing
	// twice) while this page stays mounted, so it runs on every arrival (afterNavigate, also for the
	// same URL), once the bots are loaded, and again if a redirect settles while still on /chat.
	let tries = 0;
	function redirect() {
		if (!bots.loaded || location.pathname !== '/chat' || tries >= 5) return;
		tries++;
		const base = botHref(bots.default?.id ?? 'default');
		const project = new URL(location.href).searchParams.get('project');
		void go(project ? `${base}/new` : base).then(() => {
			if (location.pathname === '/chat') setTimeout(redirect, 50);
		});
	}
	afterNavigate(() => redirect());
	$effect(() => {
		if (bots.loaded) redirect();
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
