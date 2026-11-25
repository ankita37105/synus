<script lang="ts">
	// Template gallery: category pills, search, a responsive grid (or list) of TemplateCards, empty state.
	import type { BotTemplate } from '$lib/bots/types';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import TemplateCard from './TemplateCard.svelte';
	import { TEMPLATE_CATEGORIES, filterTemplates } from './templates';

	interface Props {
		templates: BotTemplate[];
		/** ids already added (cards show "Added") */
		addedIds?: string[];
		/** ids being added right now */
		addingIds?: string[];
		categories?: readonly string[];
		category?: string;
		query?: string;
		variant?: 'grid' | 'list';
		onadd?: (t: BotTemplate) => void;
		onopen?: (t: BotTemplate) => void;
		class?: string;
	}
	let {
		templates,
		addedIds = [],
		addingIds = [],
		categories = TEMPLATE_CATEGORIES,
		category = $bindable('All'),
		query = $bindable(''),
		variant = 'grid',
		onadd,
		onopen,
		class: cls = ''
	}: Props = $props();

	const uid = `tg${Math.random().toString(36).slice(2, 9)}`;
	const shown = $derived(filterTemplates(templates, query, category));
	const options = $derived(categories.map((c) => ({ value: c, label: c })));
	const added = $derived(new Set(addedIds));
	const adding = $derived(new Set(addingIds));
	const filtered = $derived(query.trim() !== '' || (category !== 'All' && category !== ''));
</script>

<div class="flex flex-col gap-4 {cls}" data-testid="template-gallery">
	<div class="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
		<div class="min-w-0 overflow-x-auto">
			<Segmented {options} bind:value={category} size="sm" label="Template categories" />
		</div>
		<div class="relative md:w-64">
			<label class="sr-only" for="{uid}-q">Search templates</label>
			<Icon name="search" size={15} class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-subtle" />
			<input
				id="{uid}-q"
				type="search"
				bind:value={query}
				placeholder="Search templates"
				autocomplete="off"
				class="pressable h-9 coarse:h-11 w-full rounded-full border border-[var(--input-border)] bg-transparent pl-9 pr-3 text-[16px] text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-sm"
				data-testid="template-search"
			/>
		</div>
	</div>

	<p class="sr-only" aria-live="polite">
		{shown.length === 1 ? '1 template' : `${shown.length} templates`}{category !== 'All' ? ` in ${category}` : ''}
	</p>

	{#if shown.length}
		<ul
			class={variant === 'list' ? 'flex flex-col gap-2' : 'grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3'}
			aria-label="Templates"
		>
			{#each shown as t (t.id)}
				<li class="min-w-0">
					<TemplateCard
						template={t}
						{variant}
						added={added.has(t.id)}
						adding={adding.has(t.id)}
						{onadd}
						{onopen}
					/>
				</li>
			{/each}
		</ul>
	{:else}
		<div class="rounded-card border border-dashed border-border" data-testid="template-empty">
			<EmptyState
				icon="search"
				title={templates.length ? 'No templates match' : 'No templates yet'}
				body={templates.length
					? 'Try another word or category.'
					: 'Templates shared with you will show up here.'}
			>
				{#if filtered && templates.length}
					<Button
						size="sm"
						onclick={() => {
							query = '';
							category = 'All';
						}}>Clear filters</Button
					>
				{/if}
			</EmptyState>
		</div>
	{/if}
</div>
