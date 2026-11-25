<script lang="ts">
	// Controller for "add a setup pack": preview the source (nothing is created), show PackReview, install on
	// "Add pack", then a success dialog listing the folders and bots made, the routines (all OFF) and the
	// connectors still to connect. If the hub stops part way, a dialog says which bots were created and which not.
	import { goto } from '$app/navigation';
	import { templatesApi, type PackInstallResult, type PackReview as PackReviewData, type PackSource } from '$lib/api/templates';
	import { toast } from '$lib/state/toast.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import PackReview from './PackReview.svelte';
	import { packReviewNotes, plural } from './templates';

	interface Props {
		/** what to review; set to null to close. A new object starts a new review. */
		source: PackSource | null;
		connectHref?: string;
		onclose?: () => void;
		oninstalled?: (r: PackInstallResult) => void;
	}
	let { source, connectHref = '/settings/connectors', onclose, oninstalled }: Props = $props();

	let stage = $state<'idle' | 'loading' | 'review' | 'done' | 'partial'>('idle');
	let review = $state<PackReviewData | null>(null);
	let result = $state<PackInstallResult | null>(null);
	let failedBot = $state('');
	let reviewOpen = $state(false);
	let adding = $state(false);
	let seq = 0;

	$effect(() => {
		const src = source;
		const mine = ++seq;
		result = null;
		review = null;
		reviewOpen = false;
		adding = false;
		failedBot = '';
		if (!src) {
			stage = 'idle';
			return;
		}
		stage = 'loading';
		templatesApi
			.previewPack(src)
			.then((r) => {
				if (mine !== seq) return;
				review = r;
				stage = 'review';
				reviewOpen = true;
			})
			.catch((e) => {
				if (mine !== seq) return;
				stage = 'idle';
				toast.err(e);
				onclose?.();
			});
	});

	const notes = $derived(review ? packReviewNotes(review) : []);
	const missing = $derived(result?.missing_connectors ?? []);

	async function add() {
		if (!source || adding) return;
		adding = true;
		try {
			const r = await templatesApi.installPack(source);
			result = r;
			reviewOpen = false;
			stage = 'done';
			oninstalled?.(r);
		} catch (e) {
			const data = (e as { data?: { failed_bot?: string; created?: PackInstallResult } } | null)?.data;
			if (data?.created) {
				// The hub stopped part way: show what exists so nothing is a surprise.
				result = data.created;
				failedBot = data.failed_bot ?? '';
				reviewOpen = false;
				stage = 'partial';
				oninstalled?.(data.created);
			} else {
				toast.err(e);
			}
		} finally {
			adding = false;
		}
	}

	function close() {
		stage = 'idle';
		onclose?.();
	}
	async function connect() {
		close();
		await goto(connectHref);
	}
</script>

{#if stage === 'loading'}
	<p class="sr-only" role="status" data-testid="pack-loading">Loading setup pack…</p>
{/if}

{#if review && stage === 'review'}
	<PackReview {review} bind:open={reviewOpen} {adding} {notes} onadd={() => void add()} onconnect={() => void connect()} onclose={close} />
{/if}

{#if result}
	<Modal open={stage === 'done' || stage === 'partial'} title={stage === 'partial' ? 'Pack partly added' : 'Pack added'} width="max-w-md" onclose={close}>
		<div class="flex flex-col gap-4 pb-2" data-testid="pack-success" data-state={stage}>
			{#if stage === 'partial'}
				<p class="flex items-start gap-2 rounded-ctl bg-waiting-soft px-3 py-2 text-sm text-fg-2" role="alert" data-testid="pack-partial">
					<Icon name="alert" size={15} class="mt-0.5 text-waiting" />
					<span>
						{failedBot ? `${failedBot} and the bots after it were not created.` : 'Not every bot was created.'} The ones below were added. Nothing was switched
						on.
					</span>
				</p>
			{:else}
				<p class="text-sm text-muted">
					{plural(result.bots.length, 'bot', 'bots')} added in {plural(result.folders.length, 'folder', 'folders')}.
				</p>
			{/if}

			<ul class="flex flex-col gap-1" aria-label="Bots added" data-testid="pack-success-bots">
				{#each result.bots as b (b.bot.id)}
					<li class="flex items-center gap-2.5 rounded-ctl bg-raised px-3 py-1.5" data-folder={b.folder}>
						<BotAvatar look={b.bot.look} size="sm" />
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="truncate text-sm">{b.bot.name}</span>
							<span class="truncate text-meta text-subtle">{b.folder || 'No folder'}</span>
						</span>
						{#if b.routines.length}<Badge>{plural(b.routines.length, 'routine', 'routines')} off</Badge>{/if}
					</li>
				{/each}
			</ul>
			<p class="text-meta text-subtle" data-testid="pack-success-routines-off">Nothing runs until you turn a routine on.</p>

			<section aria-label="Connectors to set up">
				<h4 class="meta mb-1">Connect these apps</h4>
				{#if missing.length}
					<ul class="flex flex-col gap-1" data-testid="pack-success-missing">
						{#each missing as c (c.id)}
							<li class="flex items-center gap-2.5 rounded-ctl px-1 py-1.5">
								<Icon name="plug" size={15} class="text-subtle" />
								<span class="flex-1 text-sm">{c.name}</span>
								<Badge tone="warn">Needs connecting</Badge>
							</li>
						{/each}
					</ul>
					<div class="mt-2">
						<Button variant="secondary" size="sm" href={connectHref} onclick={() => close()}>
							<Icon name="plug" size={14} />Connect
						</Button>
					</div>
				{:else}
					<p class="text-sm text-muted">Nothing to connect.</p>
				{/if}
			</section>
		</div>
		{#snippet footer()}
			<Button variant="primary" onclick={close}>Done</Button>
		{/snippet}
	</Modal>
{/if}
