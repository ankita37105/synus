<script lang="ts">
	// Controller for "add a template": preview the source (nothing is created), show TemplateReview, install on
	// "Add bot", then a success dialog with the new bot, its routines (all OFF) and the connectors still to connect.
	// Standalone: the gallery page, onboarding, the public-link flow and the Phase 1 shell all mount this.
	import { goto } from '$app/navigation';
	import { templatesApi, type InstallResult, type Review, type TemplateSource } from '$lib/api/templates';
	import { toast } from '$lib/state/toast.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import TemplateReview from './TemplateReview.svelte';
	import { reviewNotes, reviewToDetail } from './templates';

	interface Props {
		/** what to review; set to null to close. A new object starts a new review. */
		source: TemplateSource | null;
		/** where "Connect" goes */
		connectHref?: string;
		/** the review or the success dialog was closed */
		onclose?: () => void;
		oninstalled?: (r: InstallResult) => void;
	}
	let { source, connectHref = '/settings/connectors', onclose, oninstalled }: Props = $props();

	let stage = $state<'idle' | 'loading' | 'review' | 'done'>('idle');
	let review = $state<Review | null>(null);
	let result = $state<InstallResult | null>(null);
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
		if (!src) {
			stage = 'idle';
			return;
		}
		stage = 'loading';
		templatesApi
			.preview(src)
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

	const detail = $derived(review ? reviewToDetail(review) : null);
	const notes = $derived(review ? reviewNotes(review) : []);

	async function add() {
		if (!source || adding) return;
		adding = true;
		try {
			const r = await templatesApi.install(source);
			result = r;
			reviewOpen = false;
			stage = 'done';
			oninstalled?.(r);
		} catch (e) {
			toast.err(e);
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
	<p class="sr-only" role="status" data-testid="template-loading">Loading template…</p>
{/if}

{#if detail && stage === 'review'}
	<TemplateReview template={detail} bind:open={reviewOpen} {adding} {notes} onadd={add} onconnect={() => void connect()} onclose={close} />
{/if}

{#if result}
	<Modal open={stage === 'done'} title="Bot added" width="max-w-md" onclose={close}>
		<div class="flex flex-col gap-4 pb-2" data-testid="install-success" data-bot-id={result.bot.id}>
			<div class="flex items-center gap-4">
				<BotAvatar look={result.bot.look} size="lg" />
				<div class="min-w-0">
					<h3 class="truncate text-title" data-testid="install-bot-name">{result.bot.name}</h3>
					<p class="text-meta text-subtle">
						Added with {result.memories_added}
						{result.memories_added === 1 ? 'memory' : 'memories'}
					</p>
				</div>
			</div>

			<section aria-label="Routines">
				<h4 class="meta mb-1">Routines</h4>
				{#if result.routines.length}
					<ul class="flex flex-col gap-1" data-testid="install-routines">
						{#each result.routines as r, i (i)}
							<li class="flex items-center gap-2.5 rounded-ctl bg-raised px-3 py-1.5" data-enabled="false">
								<Icon name="clock" size={14} class="text-subtle" />
								<span class="flex min-w-0 flex-1 flex-col">
									<span class="truncate text-sm">{r.name}</span>
									<span class="truncate text-meta text-subtle">{r.when}</span>
								</span>
								<Badge>Off</Badge>
							</li>
						{/each}
					</ul>
					<p class="mt-1.5 text-meta text-subtle">Nothing runs until you turn a routine on.</p>
				{:else}
					<p class="text-sm text-muted">No routines. It works when you ask.</p>
				{/if}
			</section>

			<section aria-label="Connectors to set up">
				<h4 class="meta mb-1">Connect these apps</h4>
				{#if result.missing_connectors.length}
					<ul class="flex flex-col gap-1" data-testid="install-missing">
						{#each result.missing_connectors as c (c.id)}
							<li class="flex items-center gap-2.5 rounded-ctl px-1 py-1.5">
								<Icon name="plug" size={15} class="text-subtle" />
								<span class="flex-1 text-sm">{c.name}</span>
								<Badge tone="warn">Needs connecting</Badge>
							</li>
						{/each}
					</ul>
					<div class="mt-2" data-testid="install-connect">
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
