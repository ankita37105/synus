<script lang="ts">
	// "Start with a bot": a few gallery templates as cards (used by onboarding). Add opens the review first.
	import { onMount } from 'svelte';
	import { connectorsApi } from '$lib/api';
	import { templatesApi, type Manifest, type Pack, type PackSource, type TemplateSource } from '$lib/api/templates';
	import type { BotTemplate } from '$lib/bots/types';
	import PackCard from './PackCard.svelte';
	import PackInstallFlow from './PackInstallFlow.svelte';
	import TemplateCard from './TemplateCard.svelte';
	import TemplateInstallFlow from './TemplateInstallFlow.svelte';
	import { manifestToTemplate, packToCard } from './templates';

	interface Props {
		count?: number;
		class?: string;
	}
	let { count = 6, class: cls = '' }: Props = $props();

	let manifests = $state<Manifest[]>([]);
	let names = $state<Record<string, string>>({});
	let source = $state<TemplateSource | null>(null);
	let added = $state<string[]>([]);
	let loaded = $state(false);
	let packs = $state<Pack[]>([]);
	let packSource = $state<PackSource | null>(null);
	let addedPacks = $state<string[]>([]);

	const shown = $derived(manifests.slice(0, count).map((m) => manifestToTemplate(m, names)));
	const packCards = $derived(packs.map(packToCard));

	onMount(() => {
		void (async () => {
			try {
				packs = await templatesApi.packs();
			} catch {
				/* an older hub has no packs: the row stays hidden */
			}
			try {
				manifests = await templatesApi.gallery();
			} catch {
				/* the section just stays hidden */
			}
			loaded = true;
			try {
				names = Object.fromEntries((await connectorsApi.catalog()).map((c) => [c.id, c.name]));
			} catch {
				/* ids are prettified */
			}
		})();
	});

	function open(t: BotTemplate) {
		source = { slug: t.id };
	}
</script>

{#if loaded && shown.length}
	<section class="{cls}" aria-labelledby="starter-title" data-testid="starter-bots">
		<div class="mb-3 flex items-end justify-between gap-3">
			<div>
				<h2 id="starter-title" class="text-label">Start with a bot</h2>
				<p class="text-sm text-muted">Ready-made bots you can read first and add in one step.</p>
			</div>
			<a href="/templates" class="pressable inline-flex coarse:min-h-11 items-center rounded-full px-3 py-1.5 text-sm text-fg hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" data-testid="starter-see-all">See all</a>
		</div>
		{#if packCards.length}
			<div class="mb-4" data-testid="starter-packs">
				<h3 class="meta mb-2">Setup packs: several bots in folders, added together</h3>
				<ul class="grid grid-cols-1 gap-3 sm:grid-cols-2" aria-label="Setup packs">
					{#each packCards as p (p.id)}
						<li class="min-w-0">
							<PackCard pack={p} added={addedPacks.includes(p.id)} onopen={(x) => (packSource = { slug: x.id })} />
						</li>
					{/each}
				</ul>
			</div>
		{/if}
		<ul class="grid grid-cols-1 gap-3 sm:grid-cols-2" aria-label="Starter bots">
			{#each shown as t (t.id)}
				<li class="min-w-0"><TemplateCard template={t} added={added.includes(t.id)} onadd={open} onopen={open} /></li>
			{/each}
		</ul>
	</section>
{/if}

<PackInstallFlow
	source={packSource}
	oninstalled={(r) => r.pack.slug && (addedPacks = [...addedPacks, r.pack.slug])}
	onclose={() => (packSource = null)}
/>

<TemplateInstallFlow
	{source}
	oninstalled={(r) => r.manifest.slug && (added = [...added, r.manifest.slug])}
	onclose={() => (source = null)}
/>
