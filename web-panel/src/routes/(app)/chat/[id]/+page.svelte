<script lang="ts">
	// Old chat links: /chat/<id> -> the chat's bot (/b/<bot> for a main chat, /b/<bot>/t/<id>).
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { bots } from '$lib/state/bots.svelte';
	import { chatUrl } from '$lib/state/redirects';
	import { settingsSafeRedirect } from '$lib/state/settings.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	const go = settingsSafeRedirect();
	$effect(() => {
		if (!bots.loaded || !app.dataLoaded) return;
		const id = page.params.id ?? '';
		const thread = app.threads.find((t) => t.id === id);
		void go(chatUrl(id, thread, (t) => bots.botOf(t), bots.default));
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
