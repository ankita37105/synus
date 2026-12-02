<script lang="ts">
	// Install review for a template, in a Modal. Everything shown comes from the template's author, so the
	// instructions and memories are rendered as plain text (never markdown/HTML) under a "read this" note.
	// Routines always arrive turned off; connections show which ones still need setting up.
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import TemplateIncluded from './TemplateIncluded.svelte';
	import { ago } from '$lib/util/time';
	import type { TemplateDetail } from './templates';

	interface Props {
		template: TemplateDetail;
		open?: boolean;
		/** add in flight */
		adding?: boolean;
		onadd?: (t: TemplateDetail) => void;
		/** optional "Connect" button on rows that still need connecting */
		onconnect?: (name: string) => void;
		onclose?: () => void;
		/** short notes from the hub: what was removed on the way in, skills that are not installed */
		notes?: string[];
	}
	let { template: t, open = $bindable(false), adding = false, onadd, onconnect, onclose, notes = [] }: Props = $props();

	const uid = `tr${Math.random().toString(36).slice(2, 9)}`;
	type Section = 'context' | 'connections' | 'routines';
	let expanded = $state<Record<Section, boolean>>({ context: true, connections: false, routines: false });
	const needs = $derived(t.connections.filter((c) => !c.connected).length);

	function close() {
		open = false;
		onclose?.();
	}
</script>

{#snippet row(key: Section, title: string, meta: string)}
	<button
		type="button"
		class="pressable flex w-full items-center gap-2 rounded-card px-3 py-2.5 text-left hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
		aria-expanded={expanded[key]}
		aria-controls="{uid}-{key}"
		data-testid="template-review-toggle"
		data-section={key}
		onclick={() => (expanded[key] = !expanded[key])}
	>
		<Icon name="chevron-right" size={15} class="text-subtle transition-transform duration-fast {expanded[key] ? 'rotate-90' : ''}" />
		<span class="flex-1 text-label">{title}</span>
		<span class="meta">{meta}</span>
	</button>
{/snippet}

<Modal {open} title="Review template" width="max-w-xl" onclose={close}>
	<div class="flex flex-col gap-4 pb-2" data-testid="template-review" data-template-id={t.id}>
		<div class="flex items-center gap-4">
			<BotAvatar look={t.look} size="lg" />
			<div class="min-w-0">
				<h3 class="truncate text-title">{t.name}</h3>
				<p class="text-meta text-subtle">
					{#if t.author}by {t.author}{/if}{#if t.author && t.category}&nbsp;·&nbsp;{/if}{t.category ?? ''}
				</p>
			</div>
		</div>
		<p class="text-base text-fg-2">{t.description}</p>
		{#if notes.length}
			<ul class="flex flex-col gap-1 rounded-ctl bg-raised px-3 py-2 text-sm text-fg-2" aria-label="Notes" data-testid="template-review-notes">
				{#each notes as n, i (i)}<li>{n}</li>{/each}
			</ul>
		{/if}

		<TemplateIncluded memories={t.memories.length} connectors={t.connections.length} />

		<div class="flex flex-col divide-y divide-border rounded-card border border-border">
			<div>
				{@render row(
					'context',
					'Instructions & memories',
					`${t.memories.length} ${t.memories.length === 1 ? 'memory' : 'memories'}`
				)}
				{#if expanded.context}
					<div id="{uid}-context" class="flex flex-col gap-3 px-3 pb-3">
						<p
							class="flex items-start gap-2 rounded-ctl bg-waiting-soft px-3 py-2 text-sm text-fg-2"
							data-testid="template-review-untrusted"
						>
							<Icon name="alert" size={15} class="mt-0.5 text-waiting" />
							<span>Read this before adding — templates can contain instructions.{#if t.author}
								Written by {t.author}.{/if}</span>
						</p>
						<div>
							<h4 class="meta mb-1">Instructions</h4>
							<pre
								class="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded-ctl border border-border bg-bg p-3 font-mono text-xs text-fg-2"
								data-testid="template-review-instructions">{t.instructions}</pre>
						</div>
						{#if t.memories.length}
							<div>
								<h4 class="meta mb-1">Memories it starts with</h4>
								<ul class="flex flex-col gap-1" aria-label="Memories">
									{#each t.memories as m, i (i)}
										<li class="rounded-ctl bg-raised px-3 py-1.5 text-sm text-fg-2">{m}</li>
									{/each}
								</ul>
							</div>
						{/if}
					</div>
				{/if}
			</div>

			<div>
				{@render row(
					'connections',
					'Connections needed',
					t.connections.length ? (needs ? `${needs} to connect` : 'All connected') : 'None'
				)}
				{#if expanded.connections}
					<div id="{uid}-connections" class="px-3 pb-3">
						{#if t.connections.length}
							<ul class="flex flex-col gap-1" aria-label="Connections">
								{#each t.connections as c (c.name)}
									<li class="flex items-center gap-2.5 rounded-ctl px-1 py-1.5" data-connected={c.connected ? 'true' : 'false'}>
										<Icon name="plug" size={15} class="text-subtle" />
										<span class="flex-1 text-sm">{c.name}</span>
										{#if c.connected}
											<Badge tone="ok"><Icon name="check" size={12} />Connected</Badge>
										{:else}
											<Badge tone="warn">Needs connecting</Badge>
											{#if onconnect}
												<Button size="sm" variant="ghost" onclick={() => onconnect?.(c.name)}>Connect</Button>
											{/if}
										{/if}
									</li>
								{/each}
							</ul>
						{:else}
							<p class="text-sm text-muted">This bot doesn't need any connections.</p>
						{/if}
					</div>
				{/if}
			</div>

			<div>
				{@render row('routines', 'Routines (start turned off)', `${t.routineList.length}`)}
				{#if expanded.routines}
					<div id="{uid}-routines" class="px-3 pb-3">
						{#if t.routineList.length}
							<ul class="flex flex-col gap-1" aria-label="Routines">
								{#each t.routineList as r, i (i)}
									<li class="flex items-center gap-2.5 rounded-ctl px-1 py-1.5">
										<Icon name="clock" size={15} class="text-subtle" />
										<span class="flex min-w-0 flex-1 flex-col">
											<span class="truncate text-sm">{r.name}</span>
											<span class="truncate text-meta text-subtle">{r.schedule}</span>
										</span>
										<Badge>Off</Badge>
									</li>
								{/each}
							</ul>
							<p class="mt-2 text-meta text-subtle">Nothing runs until you turn a routine on.</p>
						{:else}
							<p class="text-sm text-muted">No routines.</p>
						{/if}
					</div>
				{/if}
			</div>
		</div>
	</div>
	{#snippet footer()}
		<p class="mr-auto text-meta text-subtle">
			{t.updatedAt ? `Last updated ${ago(t.updatedAt)}` : ''}
		</p>
		<Button variant="ghost" onclick={close}>Cancel</Button>
		<span data-testid="template-review-add" class="contents">
			<Button variant="primary" loading={adding} onclick={() => onadd?.(t)}>Add Bot</Button>
		</span>
	{/snippet}
</Modal>
