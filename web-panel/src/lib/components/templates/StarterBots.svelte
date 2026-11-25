<script lang="ts">
	// "Start with a bot": a few gallery templates as cards (used by onboarding). Add opens the review first.
	import { onMount } from 'svelte';
	import { connectorsApi } from '$lib/api';
	import { templatesApi, type Manifest, type TemplateSource } from '$lib/api/templates';
	import type { BotTemplate } from '$lib/bots/types';
	import TemplateCard from './TemplateCard.svelte';
	import TemplateInstallFlow from './TemplateInstallFlow.svelte';
	import { manifestToTemplate } from './templates';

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

	const shown = $derived(manifests.slice(0, count).map((m) => manifestToTemplate(m, names)));

	onMount(() => {
		void (async () => {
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
		<ul class="grid grid-cols-1 gap-3 sm:grid-cols-2" aria-label="Starter bots">
			{#each shown as t (t.id)}
				<li class="min-w-0"><TemplateCard template={t} added={added.includes(t.id)} onadd={open} onopen={open} /></li>
			{/each}
		</ul>
	</section>
{/if}

<TemplateInstallFlow
	{source}
	oninstalled={(r) => r.manifest.slug && (added = [...added, r.manifest.slug])}
	onclose={() => (source = null)}
/>
