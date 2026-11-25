<script lang="ts">
	// Install review for a setup pack, in a Modal (same patterns as TemplateReview). It lists every folder, every
	// bot, every routine with its schedule and every connector BEFORE anything is created. Everything shown comes
	// from the pack's author, so instructions are plain text under a "read this" note. Routines arrive turned off.
	import type { PackReview } from '$lib/api/templates';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import { plural } from './templates';

	interface Props {
		review: PackReview;
		open?: boolean;
		/** install in flight */
		adding?: boolean;
		notes?: string[];
		onadd?: () => void;
		onconnect?: () => void;
		onclose?: () => void;
	}
	let { review: r, open = $bindable(false), adding = false, notes = [], onadd, onconnect, onclose }: Props = $props();

	const uid = `pr${Math.random().toString(36).slice(2, 9)}`;
	/** bots grouped by folder in the pack's folder order, then the ones without a folder; n = index in the pack */
	const numbered = $derived.by(() => {
		const all = r.bots.map((b, n) => ({ b, n }));
		const out = r.folders.map((f) => ({ folder: f.name, exists: f.exists, bots: all.filter((x) => x.b.folder === f.name) }));
		const loose = all.filter((x) => !x.b.folder);
		if (loose.length) out.push({ folder: '', exists: false, bots: loose });
		return out;
	});
	const needs = $derived(r.connectors.filter((c) => !c.connected).length);
	let openBots = $state<Record<number, boolean>>({});
	let showConnections = $state(false);

	function close() {
		open = false;
		onclose?.();
	}
</script>

<Modal {open} title="Review setup pack" width="max-w-2xl" onclose={close}>
	<div class="flex flex-col gap-4 pb-2" data-testid="pack-review" data-pack-id={r.pack.slug ?? ''}>
		<div>
			<h3 class="truncate text-title" data-testid="pack-review-name">{r.pack.name}</h3>
			<p class="text-meta text-subtle">
				{plural(r.bots.length, 'bot', 'bots')}, {plural(r.folders.length, 'folder', 'folders')}, {plural(r.routines, 'routine', 'routines')}
				(all off){#if r.pack.author}&nbsp;·&nbsp;by {r.pack.author}{/if}
			</p>
		</div>
		{#if r.pack.description}<p class="text-base text-fg-2">{r.pack.description}</p>{/if}
		<p class="flex items-start gap-2 rounded-ctl bg-waiting-soft px-3 py-2 text-sm text-fg-2" data-testid="pack-review-untrusted">
			<Icon name="alert" size={15} class="mt-0.5 text-waiting" />
			<span>Read this before adding. Bots in a pack contain instructions, and nothing runs until you turn a routine on.</span>
		</p>
		{#if notes.length}
			<ul class="flex flex-col gap-1 rounded-ctl bg-raised px-3 py-2 text-sm text-fg-2" aria-label="Notes" data-testid="pack-review-notes">
				{#each notes as n, i (i)}<li>{n}</li>{/each}
			</ul>
		{/if}

		<div class="flex flex-col gap-3" data-testid="pack-review-folders">
			{#each numbered as g (g.folder)}
				<section class="rounded-card border border-border" aria-label={g.folder ? `Folder ${g.folder}` : 'Bots without a folder'} data-folder={g.folder}>
					<h4 class="flex items-center gap-2 border-b border-border px-3 py-2 text-label">
						<Icon name="folder" size={15} class="text-subtle" />
						<span class="flex-1 truncate">{g.folder || 'No folder'}</span>
						{#if g.folder}<Badge tone={g.exists ? 'neutral' : 'ok'}>{g.exists ? 'Already there' : 'New folder'}</Badge>{/if}
					</h4>
					<ul class="divide-y divide-border">
						{#each g.bots as { b, n } (n)}
							<li data-testid="pack-review-bot" data-bot-name={b.manifest.name}>
								<button
									type="button"
									class="pressable flex w-full items-center gap-3 px-3 py-2.5 text-left hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
									aria-expanded={!!openBots[n]}
									aria-controls="{uid}-bot-{n}"
									data-testid="pack-review-bot-toggle"
									onclick={() => (openBots[n] = !openBots[n])}
								>
									<BotAvatar look={b.manifest.look} size="sm" />
									<span class="flex min-w-0 flex-1 flex-col">
										<span class="truncate text-sm font-medium">{b.manifest.name}</span>
										<span class="truncate text-meta text-subtle">{b.manifest.description ?? ''}</span>
									</span>
									<span class="meta">{plural((b.manifest.routines ?? []).length, 'routine', 'routines')}</span>
									<Icon name="chevron-right" size={15} class="text-subtle transition-transform duration-fast {openBots[n] ? 'rotate-90' : ''}" />
								</button>
								{#if openBots[n]}
									<div id="{uid}-bot-{n}" class="flex flex-col gap-3 px-3 pb-3">
										<div>
											<h5 class="meta mb-1">Instructions</h5>
											<pre
												class="max-h-44 overflow-y-auto whitespace-pre-wrap break-words rounded-ctl border border-border bg-bg p-3 font-mono text-xs text-fg-2"
												data-testid="pack-review-instructions">{b.manifest.instructions}</pre>
										</div>
										<div>
											<h5 class="meta mb-1">Routines (start turned off)</h5>
											{#if (b.manifest.routines ?? []).length}
												<ul class="flex flex-col gap-1" aria-label="Routines of {b.manifest.name}" data-testid="pack-review-routines">
													{#each b.manifest.routines ?? [] as x, i (i)}
														<li class="flex items-center gap-2.5 rounded-ctl bg-raised px-3 py-1.5">
															<Icon name="clock" size={14} class="text-subtle" />
															<span class="flex min-w-0 flex-1 flex-col">
																<span class="truncate text-sm">{x.name}</span>
																<span class="truncate text-meta text-subtle">{x.when}</span>
															</span>
															<Badge>Off</Badge>
														</li>
													{/each}
												</ul>
											{:else}
												<p class="text-sm text-muted">No routines. It works when you ask.</p>
											{/if}
										</div>
									</div>
								{/if}
							</li>
						{/each}
					</ul>
				</section>
			{/each}
		</div>

		<div class="rounded-card border border-border">
			<button
				type="button"
				class="pressable flex w-full items-center gap-2 rounded-card px-3 py-2.5 text-left hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
				aria-expanded={showConnections}
				aria-controls="{uid}-connections"
				data-testid="pack-review-connections-toggle"
				onclick={() => (showConnections = !showConnections)}
			>
				<Icon name="chevron-right" size={15} class="text-subtle transition-transform duration-fast {showConnections ? 'rotate-90' : ''}" />
				<span class="flex-1 text-label">Connections needed</span>
				<span class="meta">{r.connectors.length ? (needs ? `${needs} to connect` : 'All connected') : 'None'}</span>
			</button>
			{#if showConnections}
				<div id="{uid}-connections" class="px-3 pb-3">
					{#if r.connectors.length}
						<ul class="flex flex-col gap-1" aria-label="Connections" data-testid="pack-review-connections">
							{#each r.connectors as c (c.id)}
								<li class="flex items-center gap-2.5 rounded-ctl px-1 py-1.5" data-connected={c.connected ? 'true' : 'false'}>
									<Icon name="plug" size={15} class="text-subtle" />
									<span class="flex-1 text-sm">{c.name}</span>
									{#if c.connected}
										<Badge tone="ok"><Icon name="check" size={12} />Connected</Badge>
									{:else}
										<Badge tone="warn">Needs connecting</Badge>
									{/if}
								</li>
							{/each}
						</ul>
						{#if needs && onconnect}
							<div class="mt-2"><Button size="sm" variant="ghost" onclick={() => onconnect?.()}>Connect apps</Button></div>
						{/if}
					{:else}
						<p class="text-sm text-muted">These bots don't need any connections.</p>
					{/if}
				</div>
			{/if}
		</div>
	</div>
	{#snippet footer()}
		<Button variant="ghost" onclick={close}>Cancel</Button>
		<span data-testid="pack-review-add" class="contents">
			<Button variant="primary" loading={adding} onclick={() => onadd?.()}>Add pack</Button>
		</span>
	{/snippet}
</Modal>
