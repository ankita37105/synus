<script lang="ts">
	// Public, read-only page of a shared bot template (GET /t/{link}). Works logged out: it is listed in the route
	// guard's public paths. Everything shown is the author's text, so it is plain text (never markdown or HTML).
	import { page } from '$app/state';
	import { MOCK } from '$lib/api/client';
	import { templatesApi, type Manifest } from '$lib/api/templates';
	import { app } from '$lib/state/app.svelte';
	import { theme } from '$lib/state/theme.svelte';
	import { ago } from '$lib/util/time';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Logo from '$lib/components/Logo.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import TemplateIncluded from '$lib/components/templates/TemplateIncluded.svelte';
	import { prettyConnector, slugify } from '$lib/components/templates/templates';

	const link = $derived(page.params.link ?? '');
	let manifest = $state<Manifest | null>(null);
	let updatedAt = $state('');
	let status = $state<'loading' | 'ready' | 'gone' | 'error'>('loading');
	let seq = 0;

	$effect(() => {
		const id = link;
		const mine = ++seq;
		status = 'loading';
		manifest = null;
		templatesApi
			.publicTemplate(id)
			.then((r) => {
				if (mine !== seq) return;
				manifest = r.manifest;
				updatedAt = r.updated_at;
				status = 'ready';
			})
			.catch((e: { status?: number }) => {
				if (mine !== seq) return;
				status = e?.status === 404 ? 'gone' : 'error';
			});
	});

	const fileName = $derived(`${manifest?.slug ?? slugify(manifest?.name ?? 'bot')}.json`);

	// The hub serves the raw manifest at /t/{link}?format=json. The mock has no such URL, so build the file here.
	function download(e: MouseEvent) {
		if (!MOCK || !manifest) return;
		e.preventDefault();
		const url = URL.createObjectURL(new Blob([JSON.stringify(manifest, null, 2)], { type: 'application/json' }));
		const a = document.createElement('a');
		a.href = url;
		a.download = fileName;
		a.click();
		setTimeout(() => URL.revokeObjectURL(url), 1000);
	}
</script>

<svelte:head>
	<title>{manifest ? `${manifest.name} · Bot template` : 'Bot template'} · Synus</title>
	<meta name="robots" content="noindex" />
</svelte:head>

<div class="flex min-h-dvh flex-col bg-bg text-fg">
	<header class="border-b border-border">
		<div class="mx-auto flex h-16 w-full max-w-3xl items-center justify-between gap-4 px-6">
			<Logo href="/" size={22} />
			<button
				type="button"
				class="pressable flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
				aria-label={theme.value === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
				onclick={() => theme.toggle()}><Icon name={theme.value === 'dark' ? 'sun' : 'moon'} size={16} /></button
			>
		</div>
	</header>

	<main id="main" class="mx-auto w-full max-w-3xl flex-1 px-6 py-10">
		{#if status === 'loading'}
			<div class="flex justify-center py-20 text-subtle" role="status" aria-label="Loading"><Spinner size={20} /></div>
		{:else if status === 'gone'}
			<div class="flex flex-col items-center py-20 text-center" data-testid="public-template-gone">
				<span class="mb-4 flex h-11 w-11 items-center justify-center rounded-full border border-border text-muted"><Icon name="link" size={20} /></span>
				<h1 class="text-title">This template is not available</h1>
				<p class="mt-2 max-w-sm text-sm text-muted">The link was turned off by its author, or it never existed.</p>
				<div class="mt-6"><Button href="/" variant="secondary">Go to Synus</Button></div>
			</div>
		{:else if status === 'error' || !manifest}
			<div class="flex flex-col items-center py-20 text-center" role="alert" data-testid="public-template-error">
				<h1 class="text-title">Could not load this template</h1>
				<p class="mt-2 text-sm text-muted">Check your connection and reload the page.</p>
			</div>
		{:else}
			{@const m = manifest}
			<article class="flex flex-col gap-6" data-testid="public-template" data-link={link}>
				<div class="flex items-center gap-4">
					<BotAvatar look={m.look} size="lg" />
					<div class="min-w-0 flex-1">
						<h1 class="truncate text-title" data-testid="public-template-name">{m.name}</h1>
						<p class="text-meta text-subtle">
							{#if m.author}by {m.author}{/if}{#if m.author && m.category}&nbsp;·&nbsp;{/if}{m.category ?? ''}{#if m.label}&nbsp;·&nbsp;{m.label}{/if}
							{#if updatedAt}&nbsp;·&nbsp;updated {ago(updatedAt)}{/if}
						</p>
					</div>
				</div>
				{#if m.description}<p class="text-base text-fg-2">{m.description}</p>{/if}

				<div class="flex flex-wrap items-center gap-2">
					<span class="contents" data-testid="public-template-add">
						<Button variant="primary" href="/templates?link={encodeURIComponent(link)}"><Icon name="plus" size={14} />Add to Synus</Button>
					</span>
					<a
						href="/t/{encodeURIComponent(link)}?format=json"
						download={fileName}
						onclick={download}
						class="pressable inline-flex h-10 items-center gap-1.5 rounded-full border border-border-strong px-4 text-sm font-medium hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
						data-testid="public-template-download"><Icon name="download" size={14} />Download JSON</a
					>
					{#if app.status !== 'authed'}<span class="text-meta text-subtle">You will be asked to log in first.</span>{/if}
				</div>

				<TemplateIncluded memories={m.memories?.length ?? 0} connectors={m.connectors?.length ?? 0} />

				<p class="flex items-start gap-2 rounded-ctl bg-waiting-soft px-3 py-2 text-sm text-fg-2" data-testid="public-template-untrusted">
					<Icon name="alert" size={15} class="mt-0.5 text-waiting" />
					<span>Read this before adding. Templates contain instructions written by someone else{m.author ? ` (${m.author})` : ''}.</span>
				</p>

				<section aria-labelledby="pt-instr">
					<h2 id="pt-instr" class="meta mb-1">Instructions</h2>
					<pre
						class="max-h-96 overflow-y-auto whitespace-pre-wrap break-words rounded-ctl border border-border bg-surface p-3 font-mono text-xs text-fg-2"
						data-testid="public-template-instructions">{m.instructions}</pre>
				</section>

				{#if m.memories?.length}
					<section aria-labelledby="pt-mem">
						<h2 id="pt-mem" class="meta mb-1">Memories it starts with</h2>
						<ul class="flex flex-col gap-1" data-testid="public-template-memories">
							{#each m.memories as mem, i (i)}
								<li class="rounded-ctl bg-raised px-3 py-1.5 text-sm text-fg-2">{mem.text}</li>
							{/each}
						</ul>
					</section>
				{/if}

				<div class="grid gap-6 sm:grid-cols-2">
					<section aria-labelledby="pt-skills">
						<h2 id="pt-skills" class="meta mb-1">Skills</h2>
						{#if m.skills?.length}
							<ul class="flex flex-wrap gap-1.5" data-testid="public-template-skills">
								{#each m.skills as s (s)}<li class="inline-flex h-6 items-center rounded-full bg-raised px-2 text-micro text-muted">{s}</li>{/each}
							</ul>
						{:else}<p class="text-sm text-muted">None</p>{/if}
					</section>
					<section aria-labelledby="pt-conn">
						<h2 id="pt-conn" class="meta mb-1">Connectors</h2>
						{#if m.connectors?.length}
							<ul class="flex flex-wrap gap-1.5" data-testid="public-template-connectors">
								{#each m.connectors as c (c)}
									<li class="inline-flex h-6 items-center gap-1 rounded-full border border-border px-2 text-micro text-muted"><Icon name="plug" size={11} class="text-subtle" />{prettyConnector(c)}</li>
								{/each}
							</ul>
						{:else}<p class="text-sm text-muted">None</p>{/if}
					</section>
				</div>

				<section aria-labelledby="pt-rout">
					<h2 id="pt-rout" class="meta mb-1">Routines (start turned off)</h2>
					{#if m.routines?.length}
						<ul class="flex flex-col gap-1" data-testid="public-template-routines">
							{#each m.routines as r, i (i)}
								<li class="flex items-center gap-2.5 rounded-ctl bg-raised px-3 py-1.5">
									<Icon name="clock" size={14} class="text-subtle" />
									<span class="flex min-w-0 flex-1 flex-col">
										<span class="truncate text-sm">{r.name}</span>
										<span class="truncate text-meta text-subtle">{r.when}</span>
									</span>
									<Badge>Off</Badge>
								</li>
							{/each}
						</ul>
					{:else}<p class="text-sm text-muted">No routines.</p>{/if}
				</section>
			</article>
		{/if}
	</main>
</div>
