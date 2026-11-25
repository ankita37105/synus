<script lang="ts">
	// Template gallery: the built-in starters, a link box, a file import and a way into the "New bot" interview.
	// Everything goes through TemplateInstallFlow (review first, then install).
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { connectorsApi } from '$lib/api';
	import { templatesApi, type Manifest, type TemplateSource } from '$lib/api/templates';
	import { toast } from '$lib/state/toast.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import TemplateGallery from '$lib/components/templates/TemplateGallery.svelte';
	import TemplateInstallFlow from '$lib/components/templates/TemplateInstallFlow.svelte';
	import { manifestToTemplate, parseLinkInput, parseTemplateFile } from '$lib/components/templates/templates';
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

	const templates = $derived(manifests.map((m) => manifestToTemplate(m, names)));

	onMount(() => {
		void (async () => {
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
		if (file.size > 256 * 1024) return void toast.push('err', 'That file is larger than 256 KB, too big for a template.');
		const parsed = parseTemplateFile(await file.text());
		if ('error' in parsed) return void toast.push('err', parsed.error);
		source = { manifest: parsed.manifest, source: 'file' };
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
		<TemplateGallery {templates} addedIds={added} bind:category bind:query onadd={open} onopen={open} />
	{/if}
</div>

<TemplateInstallFlow
	{source}
	oninstalled={(r) => installed(r.manifest.slug)}
	onclose={() => (source = null)}
/>
