<script lang="ts">
	// Old chat links: /chat/<id> -> the chat's bot (/b/<bot> for a main chat, /b/<bot>/t/<id>).
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import { bots } from '$lib/state/bots.svelte';
	import { chatUrl, withQuery } from '$lib/state/redirects';
	import Spinner from '$lib/components/Spinner.svelte';

	$effect(() => {
		if (!bots.loaded || !app.dataLoaded) return;
		const id = page.params.id ?? '';
		const thread = app.threads.find((t) => t.id === id);
		void goto(withQuery(chatUrl(id, thread, (t) => bots.botOf(t), bots.default), page.url), { replaceState: true });
	});
</script>

<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
