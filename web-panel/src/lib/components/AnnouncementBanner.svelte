<script lang="ts">
	// Slim banner(s) at the top of the app for active announcements. Dismissible per id.
	import { onMount } from 'svelte';
	import { announcements } from '$lib/state/announcements.svelte';
	import Icon from './Icon.svelte';

	onMount(() => {
		void announcements.load();
		const t = setInterval(() => void announcements.load(), 5 * 60_000);
		return () => clearInterval(t);
	});
</script>

{#each announcements.visible as a (a.id)}
	<div
		class="flex shrink-0 items-start gap-3 border-b border-border bg-surface px-4 py-2.5 text-sm"
		role={a.level === 'warn' ? 'alert' : 'status'}
		data-testid="announcement"
	>
		<span
			class="mt-[7px] h-1.5 w-1.5 shrink-0 rounded-full"
			style="background:{a.level === 'warn' ? 'var(--st-waiting)' : 'var(--accent)'}"
			aria-hidden="true"
		></span>
		<p class="min-w-0 flex-1 whitespace-pre-line break-words">
			<span class="font-medium">{a.title}</span>{#if a.body}<span class="text-muted"> {a.body}</span>{/if}
		</p>
		<button
			type="button"
			class="pressable -my-1 flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
			aria-label="Dismiss announcement: {a.title}"
			onclick={() => announcements.dismiss(a.id)}
		>
			<Icon name="x" size={14} />
		</button>
	</div>
{/each}
