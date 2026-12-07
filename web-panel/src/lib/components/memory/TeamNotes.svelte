<script lang="ts">
	// The live notes board of a mission or root task (helpers post findings here, docs/autonomy-contract.md 7.1/7.4).
	// Collapsed it is one quiet line, "Team notes (N)"; nothing shows while the board is empty.
	import { onDestroy, untrack } from 'svelte';
	import { api, type Note } from '$lib/api';
	import { ago } from '$lib/util/time';
	import Icon from '../Icon.svelte';

	interface Props {
		board: string;
		/** refresh while open (ms); 0 = only on open */
		refreshMs?: number;
		/** one inline chip "Notes N" (the list opens as a small popover) instead of the full-width row */
		compact?: boolean;
	}
	let { board, refreshMs = 15_000, compact = false }: Props = $props();

	let notes = $state<Note[]>([]);
	let open = $state(false);
	let timer: ReturnType<typeof setInterval> | null = null;

	async function load() {
		const b = board;
		try {
			const list = await api.notes(b);
			if (b === board) notes = list;
		} catch {
			// notes are a nice-to-have: a failed read keeps the last list
		}
	}
	// (re)load when the board changes, e.g. moving between mission chats while the bar stays mounted
	$effect(() => {
		void board;
		untrack(() => {
			notes = [];
			void load();
		});
	});
	onDestroy(() => timer && clearInterval(timer));

	function toggle() {
		open = !open;
		if (timer) clearInterval(timer);
		timer = null;
		if (open) {
			void load();
			if (refreshMs > 0) timer = setInterval(load, refreshMs);
		}
	}
</script>

{#if notes.length && compact}
	<span class="relative inline-flex shrink-0" data-testid="team-notes">
		<button
			type="button"
			class="pressable inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-xs text-muted hover:bg-hover hover:text-fg coarse:min-h-11"
			title="Notes the helpers left for the team"
			aria-expanded={open}
			onclick={toggle}
			data-testid="team-notes-toggle"
		>
			<Icon name="users" size={11} />
			Notes {notes.length}
		</button>
		{#if open}
			<ol class="absolute right-0 top-full z-popover mt-1 max-h-60 w-72 max-w-[80vw] space-y-1.5 overflow-y-auto rounded-xl border border-border bg-surface p-3 shadow-lg" data-testid="team-notes-list">
				{#each notes as n (n.id)}
					<li class="text-sm">
						<span class="meta">{n.author} · {ago(n.created_at)}</span>
						<p class="text-fg-2">{n.text}</p>
					</li>
				{/each}
			</ol>
		{/if}
	</span>
{:else if notes.length}
	<div class="mx-auto w-full max-w-col pb-2" data-testid="team-notes">
		<button
			type="button"
			class="pressable inline-flex h-7 items-center gap-1.5 rounded-full px-2 text-sm text-muted hover:bg-hover hover:text-fg"
			aria-expanded={open}
			onclick={toggle}
			data-testid="team-notes-toggle"
		>
			<Icon name="users" size={13} />
			Team notes ({notes.length})
		</button>
		{#if open}
			<ol class="mt-1 max-h-48 space-y-1.5 overflow-y-auto border-l border-border pl-3" data-testid="team-notes-list">
				{#each notes as n (n.id)}
					<li class="text-sm">
						<span class="meta">{n.author} · {ago(n.created_at)}</span>
						<p class="text-fg-2">{n.text}</p>
					</li>
				{/each}
			</ol>
		{/if}
	</div>
{/if}
