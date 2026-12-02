<script lang="ts">
	// Template gallery: the built-in starters, a link box, a file import and a way into the "New bot" interview.
	// Everything goes through TemplateInstallFlow (review first, then install).
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { connectorsApi } from '$lib/api';
	import { templatesApi, type SharedTemplateView, type Manifest, type Pack, type PackSource, type TemplateSource } from '$lib/api/templates';
	import { toast } from '$lib/state/toast.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import TemplateGallery from '$lib/components/templates/TemplateGallery.svelte';
	import TemplateInstallFlow from '$lib/components/templates/TemplateInstallFlow.svelte';
	import PackCard from '$lib/components/templates/PackCard.svelte';
	import PackInstallFlow from '$lib/components/templates/PackInstallFlow.svelte';
	import {
		filterPacks,
		manifestToTemplate,
		packToCard,
		parseLinkInput,
		parseTemplateOrPackFile
	} from '$lib/components/templates/templates';
	import type { BotTemplate } from '$lib/bots/types';

	let manifests = $state<Manifest[]>([]);
	let names = $state<Record<string, string>>({});
	let loading = $state(true);
	let failed = $state('');
	let category = $state('All');
	let query = $state('');
	let source = $state<TemplateSource | null>(null);
	let added = $state<string[]>([]);
	let linkText = $state('');
	let linkError = $state('');
	let fileInput = $state<HTMLInputElement | null>(null);

	// Templates teammates shared with this account (the Team allow-list); empty on an older hub.
	let shared = $state<SharedTemplateView[]>([]);

	let packs = $state<Pack[]>([]);
	let packSource = $state<PackSource | null>(null);
	let addedPacks = $state<string[]>([]);

	const templates = $derived(manifests.map((m) => manifestToTemplate(m, names)));
	// Packs follow the search box and show under "All" (a pack spans categories).
	const packCards = $derived(category === 'All' ? filterPacks(packs.map(packToCard), query) : []);

	onMount(() => {
		void (async () => {
			try {
				packs = await templatesApi.packs();
			} catch {
				/* an older hub has no packs: the section stays hidden */
			}
			try {
				shared = await templatesApi.sharedWithMe();
			} catch {
				/* an older hub has no team sharing: the section stays hidden */
			}
			try {
				manifests = await templatesApi.gallery();
			} catch (e) {
				failed = e instanceof Error ? e.message : 'Could not load templates.';
			} finally {
				loading = false;
			}
			// connector names for the chips (best effort; ids are prettified otherwise)
			try {
				const cat = await connectorsApi.catalog();
				names = Object.fromEntries(cat.map((c) => [c.id, c.name]));
			} catch {
				/* chips keep the prettified ids */
			}
		})();
		// /templates?link=ID opens the review of a shared template (from the public /t/ page)
		const link = page.url.searchParams.get('link');
		if (link) source = { link_id: link };
	});

	function open(t: BotTemplate) {
		source = { slug: t.id };
	}
	function openLink(e: Event) {
		e.preventDefault();
		const id = parseLinkInput(linkText);
		if (!id) {
			linkError = 'Paste a template link (…/t/abc123) or its id.';
			return;
		}
		linkError = '';
		source = { link_id: id };
	}
	async function onFile(e: Event) {
		const input = e.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		if (file.size > 1024 * 1024) return void toast.push('err', 'That file is larger than 1 MB, too big for a template or pack.');
		const parsed = parseTemplateOrPackFile(await file.text());
		if ('error' in parsed) return void toast.push('err', parsed.error);
		if (parsed.kind === 'pack') packSource = { manifest: parsed.pack };
		else source = { manifest: parsed.manifest, source: 'file' };
	}
	function openPack(id: string) {
		packSource = { slug: id };
	}
	function installed(slug: string | undefined) {
		if (slug) added = [...added, slug];
	}
</script>

<svelte:head><title>Templates · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-5xl px-5 py-10 sm:px-8">
	<PageHeader title="Templates" subtitle="Start a bot from a ready-made one. You read everything before it is added; routines start turned off.">
		{#snippet actions()}
			<span data-testid="templates-new-bot" class="contents"><Button href="/bots/new" variant="primary" size="sm"><Icon name="plus" size={14} />New bot</Button></span>
			<span data-testid="templates-import" class="contents">
				<Button variant="secondary" size="sm" onclick={() => fileInput?.click()}><Icon name="file" size={14} />Import file</Button>
			</span>
			<span data-testid="templates-share" class="contents"><Button href="/templates/share/agent" variant="ghost" size="sm"><Icon name="link" size={14} />Share a bot</Button></span>
		{/snippet}
	</PageHeader>

	<input
		bind:this={fileInput}
		type="file"
		accept="application/json,.json"
		class="sr-only"
		tabindex="-1"
		aria-label="Import a template file"
		data-testid="template-import-input"
		onchange={onFile}
	/>

	<form class="mb-6 flex flex-col gap-1.5" onsubmit={openLink} data-testid="template-link-form">
		<label class="meta" for="template-link-input">Have a link?</label>
		<div class="flex items-center gap-2">
			<input
				id="template-link-input"
				bind:value={linkText}
				placeholder="Paste a template link or id"
				autocomplete="off"
				spellcheck="false"
				class="pressable h-9 coarse:h-11 min-w-0 flex-1 rounded-full border border-[var(--input-border)] bg-transparent px-4 text-[16px] text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-sm"
				aria-invalid={linkError ? 'true' : undefined}
				data-testid="template-link-input"
			/>
			<Button type="submit" size="sm" variant="secondary">Review</Button>
		</div>
		{#if linkError}<p class="text-sm text-danger" role="alert" data-testid="template-link-error">{linkError}</p>{/if}
	</form>

	{#if loading}
		<div class="flex justify-center py-16 text-subtle" role="status" aria-label="Loading"><Spinner size={20} /></div>
	{:else if failed}
		<div class="rounded-card border border-dashed border-border"><EmptyState icon="alert" title="Could not load templates" body={failed} /></div>
	{:else}
		{#if shared.length}
			<section class="mb-8" aria-labelledby="shared-title" data-testid="shared-section">
				<h2 id="shared-title" class="text-label">Shared with you</h2>
				<p class="mb-3 text-sm text-muted">Templates other people on Synus shared with your account. You review everything before it is added.</p>
				<ul class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-label="Shared with you">
					{#each shared as t (t.id)}
						<li class="min-w-0">
							<div class="flex h-full flex-col gap-2 rounded-card border border-border bg-surface p-4" data-testid="shared-template" data-id={t.id}>
								<p class="truncate text-label">{t.name}</p>
								<p class="text-meta text-subtle">From {t.owner_name || 'a teammate'}</p>
								{#if t.manifest?.description}<p class="line-clamp-2 text-sm text-fg-2">{t.manifest.description}</p>{/if}
								<div class="mt-auto pt-1">
									<Button size="sm" variant="secondary" onclick={() => (source = { shared_id: t.id })}>Review and add</Button>
								</div>
							</div>
						</li>
					{/each}
				</ul>
			</section>
		{/if}
		{#if packCards.length}
			<section class="mb-8" aria-labelledby="packs-title" data-testid="pack-section">
				<h2 id="packs-title" class="text-label">Setup packs</h2>
				<p class="mb-3 text-sm text-muted">A few bots in their folders, added together. You review every bot and routine first.</p>
				<ul class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-label="Setup packs">
					{#each packCards as p (p.id)}
						<li class="min-w-0"><PackCard pack={p} added={addedPacks.includes(p.id)} onopen={(x) => openPack(x.id)} /></li>
					{/each}
				</ul>
			</section>
		{/if}
		<TemplateGallery {templates} addedIds={added} bind:category bind:query onadd={open} onopen={open} />
	{/if}
</div>

<PackInstallFlow
	source={packSource}
	oninstalled={(r) => r.pack.slug && (addedPacks = [...addedPacks, r.pack.slug])}
	onclose={() => (packSource = null)}
/>
<TemplateInstallFlow
	{source}
	oninstalled={(r) => installed(r.manifest.slug)}
	onclose={() => (source = null)}
/>
