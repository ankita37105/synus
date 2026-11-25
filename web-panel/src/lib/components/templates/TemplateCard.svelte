<script lang="ts">
	// Gallery card for a bot template. Grid: a card. List: a row. The name opens the review (whole card is the
	// hit area through a stretched link); the Add button sits above it and adds straight away.
	import type { BotTemplate } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import { plural, splitConnectors } from './templates';

	interface Props {
		template: BotTemplate;
		variant?: 'grid' | 'list';
		/** already added: the button turns into a quiet "Added" state */
		added?: boolean;
		/** add in flight */
		adding?: boolean;
		onadd?: (t: BotTemplate) => void;
		/** open the review (TemplateReview) */
		onopen?: (t: BotTemplate) => void;
		class?: string;
	}
	let { template: t, variant = 'grid', added = false, adding = false, onadd, onopen, class: cls = '' }: Props = $props();

	const uid = `tc${Math.random().toString(36).slice(2, 9)}`;
	const conn = $derived(splitConnectors(t.connectors));
	const list = $derived(variant === 'list');
</script>

{#snippet chips()}
	<ul class="flex min-w-0 flex-wrap items-center gap-1.5" aria-label="About {t.name}">
		{#if t.category}
			<li class="inline-flex h-6 items-center rounded-full bg-raised px-2 text-micro text-muted">{t.category}</li>
		{/if}
		{#if t.routines}
			<li class="inline-flex h-6 items-center gap-1 rounded-full bg-raised px-2 text-micro text-muted">
				<Icon name="clock" size={12} />{plural(t.routines, 'routine', 'routines')}
			</li>
		{/if}
		{#each conn.shown as c (c)}
			<li
				class="inline-flex h-6 items-center gap-1 rounded-full border border-border px-2 text-micro text-muted"
				title={c}
			>
				<Icon name="plug" size={11} class="text-subtle" />{c}
			</li>
		{/each}
		{#if conn.more}
			<li class="inline-flex h-6 items-center rounded-full border border-border px-2 text-micro text-muted">
				<span aria-hidden="true">+{conn.more}</span><span class="sr-only">and {conn.more} more connectors</span>
			</li>
		{/if}
	</ul>
{/snippet}

{#snippet addButton()}
	<button
		type="button"
		class="pressable relative z-[1] inline-flex h-8 coarse:h-11 shrink-0 items-center gap-1.5 rounded-full px-3.5 text-sm font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg disabled:cursor-not-allowed {added
			? 'border border-transparent bg-done-soft text-done'
			: 'border border-border-strong text-fg hover:bg-hover'}"
		disabled={added || adding}
		aria-label={added ? `${t.name} added` : `Add ${t.name}`}
		data-testid="template-add"
		data-state={added ? 'added' : adding ? 'adding' : 'idle'}
		onclick={() => onadd?.(t)}
	>
		{#if adding}<Spinner size={13} />Adding{:else if added}<Icon name="check" size={14} />Added{:else}<Icon
				name="plus"
				size={14}
			/>Add{/if}
	</button>
{/snippet}

<article
	class="group relative flex rounded-card border border-border bg-surface transition-colors duration-fast hover:border-border-strong {list
		? 'items-center gap-3 px-3 py-2.5'
		: 'h-full flex-col gap-3 p-4'} {cls}"
	aria-labelledby="{uid}-name"
	data-testid="template-card"
	data-template-id={t.id}
	data-variant={variant}
>
	<div class="flex min-w-0 items-start gap-3 {list ? 'flex-1 items-center' : ''}">
		<BotAvatar look={t.look} size={list ? 'sm' : 'md'} />
		<div class="min-w-0 flex-1">
			<h3 class="truncate text-label" id="{uid}-name">
				{#if onopen}
					<button
						type="button"
						class="text-left after:absolute after:inset-0 after:rounded-card after:content-[''] focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring"
						onclick={() => onopen?.(t)}
						data-testid="template-open">{t.name}</button
					>
				{:else}{t.name}{/if}
			</h3>
			{#if t.author}<p class="truncate text-meta text-subtle">by {t.author}</p>{/if}
			{#if list}<p class="truncate text-sm text-muted">{t.description}</p>{/if}
		</div>
	</div>
	{#if list}
		<div class="hidden max-w-[45%] shrink-0 md:block">{@render chips()}</div>
		{@render addButton()}
	{:else}
		<p class="line-clamp-2 text-sm text-muted">{t.description}</p>
		<div class="mt-auto flex items-end justify-between gap-3">
			{@render chips()}
			{@render addButton()}
		</div>
	{/if}
</article>
