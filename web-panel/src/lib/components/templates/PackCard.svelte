<script lang="ts">
	// Gallery card for a setup pack: its folders, the bots inside (as a stack of avatars) and how many routines.
	// The whole card opens the install review (nothing is created until the review says "Add pack").
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { plural, type PackCardData } from './templates';

	interface Props {
		pack: PackCardData;
		/** the pack was installed in this session */
		added?: boolean;
		onopen?: (p: PackCardData) => void;
		class?: string;
	}
	let { pack: p, added = false, onopen, class: cls = '' }: Props = $props();

	const uid = `pc${Math.random().toString(36).slice(2, 9)}`;
	const AVATARS = 5;
</script>

<article
	class="group relative flex h-full flex-col gap-3 rounded-card border border-border bg-surface p-4 transition-colors duration-fast hover:border-border-strong {cls}"
	aria-labelledby="{uid}-name"
	data-testid="pack-card"
	data-pack-id={p.id}
>
	<div class="flex min-w-0 items-start gap-3">
		<span class="flex shrink-0 -space-x-2" aria-hidden="true">
			{#each p.bots.slice(0, AVATARS) as b, i (i)}
				<span class="rounded-full ring-2 ring-surface"><BotAvatar look={b.look} size="sm" /></span>
			{/each}
		</span>
		<div class="min-w-0 flex-1">
			<h3 class="truncate text-label" id="{uid}-name">
				{#if onopen}
					<button
						type="button"
						class="text-left after:absolute after:inset-0 after:rounded-card after:content-[''] focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring"
						onclick={() => onopen?.(p)}
						data-testid="pack-open">{p.name}</button
					>
				{:else}{p.name}{/if}
			</h3>
			<p class="truncate text-meta text-subtle">
				{plural(p.bots.length, 'bot', 'bots')}{#if p.author}&nbsp;·&nbsp;by {p.author}{/if}
			</p>
		</div>
	</div>
	<p class="line-clamp-3 text-sm text-muted">{p.description}</p>
	<ul class="mt-auto flex min-w-0 flex-wrap items-center gap-1.5" aria-label="About {p.name}">
		{#each p.folders as f (f)}
			<li class="inline-flex h-6 items-center gap-1 rounded-full bg-raised px-2 text-micro text-muted">
				<Icon name="folder" size={12} />{f}
			</li>
		{/each}
		{#if p.routines}
			<li class="inline-flex h-6 items-center gap-1 rounded-full border border-border px-2 text-micro text-muted">
				<Icon name="clock" size={12} />{plural(p.routines, 'routine', 'routines')}, off
			</li>
		{/if}
		{#if added}
			<li class="inline-flex h-6 items-center gap-1 rounded-full bg-done-soft px-2 text-micro text-done" data-testid="pack-added">
				<Icon name="check" size={12} />Added
			</li>
		{/if}
	</ul>
	<div class="flex justify-end">
		<button
			type="button"
			class="pressable relative z-[1] inline-flex h-8 coarse:h-11 items-center rounded-full bg-fg px-3.5 text-sm font-medium text-bg hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg"
			aria-label="Use {p.name}"
			data-testid="pack-use"
			onclick={() => onopen?.(p)}>Use</button
		>
	</div>
</article>
