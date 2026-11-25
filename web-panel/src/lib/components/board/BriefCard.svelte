<script lang="ts">
	// The daily brief, built from DigestCard: what happened, what needs you, what is blocked.
	// A quiet day is one calm line. Pass a Brief, or leave it out and the card loads GET /api/brief.
	import { onMount } from 'svelte';
	import { getBrief, type Brief, type BriefItem } from '$lib/api/board';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { ago } from '$lib/util/time';

	interface Props {
		brief?: Brief | null;
		/** open a bot chat or a task; defaults to a link to the chat */
		onopen?: (item: BriefItem) => void;
		ondismiss?: () => void;
	}
	let { brief: given = null, onopen, ondismiss }: Props = $props();

	let fetched = $state<Brief | null>(null);
	const brief = $derived(given ?? fetched);
	onMount(() => {
		if (given) return;
		getBrief().then(
			(b) => (fetched = b),
			() => {} // no brief on this hub: the card stays away
		);
	});

	const SECTIONS = [
		{ key: 'needs_you', title: 'Needs you', dot: 'waiting' },
		{ key: 'blocked', title: 'Blocked', dot: 'error' },
		{ key: 'happened', title: 'What happened', dot: 'done' }
	] as const;
</script>

{#if brief}
	<section class="rise rounded-card border border-border bg-surface px-4 py-3" aria-label="Daily brief" data-testid="brief-card" data-quiet={brief.quiet}>
		<header class="mb-2 flex items-center justify-between gap-3">
			<h2 class="text-label text-fg">Daily brief</h2>
			<span class="flex items-center gap-2">
				{#if brief.generated_at}<span class="text-meta text-subtle">{ago(brief.generated_at)}</span>{/if}
				{#if ondismiss}
					<button type="button" class="pressable inline-flex h-6 w-6 coarse:h-11 coarse:w-11 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg" aria-label="Dismiss" onclick={ondismiss}>
						<Icon name="x" size={13} />
					</button>
				{/if}
			</span>
		</header>
		{#if brief.quiet}
			<p class="py-1 text-sm text-muted" data-testid="brief-quiet">A quiet day. Nothing happened and nothing needs you.</p>
		{:else}
			{#each SECTIONS as s (s.key)}
				{@const rows = brief.sections[s.key]}
				{#if rows.length}
					<div class="mb-2 last:mb-0" data-testid="brief-section" data-section={s.key}>
						<h3 class="mb-1 flex items-center gap-2 text-xs font-medium uppercase tracking-wide text-subtle">
							<Dot state={s.dot} size={6} />{s.title} <span class="tabular-nums">{rows.length}</span>
						</h3>
						<ul class="divide-y divide-border">
							{#each rows as it, i (`${it.kind}/${it.item_id ?? it.task_id ?? i}`)}
								<li class="flex items-start gap-2 py-1.5" data-testid="brief-item">
									<div class="min-w-0 flex-1">
										{#if onopen}
											<button type="button" class="block max-w-full truncate text-left text-sm text-fg hover:underline" onclick={() => onopen?.(it)}>{it.title}</button>
										{:else if it.thread_id}
											<a href="/chat/{it.thread_id}" class="block max-w-full truncate text-sm text-fg hover:underline">{it.title}</a>
										{:else}
											<p class="truncate text-sm text-fg">{it.title}</p>
										{/if}
										{#if it.text}<p class="text-sm {s.key === 'blocked' ? 'text-waiting' : 'text-muted'}">{it.text}</p>{/if}
									</div>
								</li>
							{/each}
						</ul>
					</div>
				{/if}
			{/each}
		{/if}
	</section>
{/if}
