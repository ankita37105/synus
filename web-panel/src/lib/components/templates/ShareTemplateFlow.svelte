<script lang="ts">
	// "Share as template" for one bot: export (the hub scans for secrets), show what was left out or why it was
	// refused, then ShareTemplate (create link / copy / stop sharing). Mount it from BotSettings' `onshare`.
	import { ApiError } from '$lib/api/client';
	import { secretFindings, templatesApi, type Finding, type SavedTemplateView, type TemplateSource } from '$lib/api/templates';
	import type { BotLook } from '$lib/bots/types';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ShareTemplate from './ShareTemplate.svelte';
	import TemplateInstallFlow from './TemplateInstallFlow.svelte';

	interface Props {
		botId: string;
		botName: string;
		look: BotLook;
		/** true starts the export. */
		open: boolean;
		/** 'modal' (default) wraps it in a dialog; 'inline' renders the content in place */
		mode?: 'modal' | 'inline';
		onclose?: () => void;
	}
	let { botId, botName, look, open, mode = 'modal', onclose }: Props = $props();

	let phase = $state<'idle' | 'exporting' | 'ready' | 'refused' | 'error'>('idle');
	let tpl = $state<SavedTemplateView | null>(null);
	let stripped = $state<Finding[]>([]);
	let findings = $state<Finding[]>([]);
	let message = $state('');
	let busy = $state(false);
	let teamError = $state('');
	let viewSource = $state<TemplateSource | null>(null);
	let seq = 0;

	async function run() {
		const mine = ++seq;
		phase = 'exporting';
		tpl = null;
		stripped = [];
		findings = [];
		message = '';
		try {
			const r = await templatesApi.exportBot(botId);
			if (mine !== seq) return;
			tpl = r.template;
			stripped = r.stripped ?? [];
			phase = 'ready';
		} catch (e) {
			if (mine !== seq) return;
			if (e instanceof ApiError && e.code === 'secret_found') {
				findings = secretFindings(e);
				phase = 'refused';
			} else {
				message = e instanceof Error ? e.message : 'Could not prepare the template.';
				phase = 'error';
			}
		}
	}

	$effect(() => {
		if (open) void run();
		else {
			seq++;
			phase = 'idle';
		}
	});

	async function createLink() {
		if (!tpl || busy) return;
		busy = true;
		try {
			const l = await templatesApi.createLink(tpl.id);
			tpl = { ...tpl, link_id: l.link_id, url: l.url };
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
	async function shareTeam(email: string) {
		if (!tpl || busy) return;
		busy = true;
		teamError = '';
		try {
			// exclusive on the hub: sharing with a team turns the public link off
			const r = await templatesApi.setVisibility(tpl.id, 'team', [email]);
			tpl = { ...tpl, ...r.template, manifest: tpl.manifest };
		} catch (e) {
			teamError = e instanceof Error ? e.message : 'Could not share.';
		} finally {
			busy = false;
		}
	}
	async function unshare(email: string) {
		if (!tpl || busy) return;
		busy = true;
		try {
			const r = await templatesApi.removeShare(tpl.id, email);
			tpl = { ...tpl, ...r.template, manifest: tpl.manifest };
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
	async function stop() {
		if (!tpl || busy) return;
		busy = true;
		try {
			await templatesApi.revokeLink(tpl.id);
			tpl = { ...tpl, link_id: null, url: null };
			toast.push('ok', 'Sharing stopped. The old link no longer works.');
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
</script>

{#snippet content()}
	<div class="flex flex-col gap-4" data-testid="share-flow" data-phase={phase}>
		{#if phase === 'exporting' || phase === 'idle'}
			<div class="flex items-center gap-2 py-6 text-sm text-muted" role="status" data-testid="share-exporting">
				<Spinner size={16} />Checking {botName} for secrets and personal details…
			</div>
		{:else if phase === 'refused'}
			<div class="flex flex-col gap-3 rounded-card border border-danger bg-danger-soft p-4" role="alert" data-testid="share-refused">
				<p class="flex items-center gap-2 text-label text-danger"><Icon name="shield" size={16} />Not shared: it looks like {botName} contains a secret</p>
				<p class="text-sm text-fg-2">Templates are public text. Remove the following from the bot, then try again.</p>
				<ul class="flex flex-col gap-1" data-testid="share-findings">
					{#each findings as f, i (i)}
						<li class="rounded-ctl bg-surface px-3 py-1.5 text-sm" data-field={f.field}><span class="font-mono text-xs text-fg-2">{f.field}</span> · {f.reason}</li>
					{/each}
				</ul>
				<div><Button size="sm" variant="secondary" onclick={() => void run()}>Check again</Button></div>
			</div>
		{:else if phase === 'error'}
			<div class="rounded-card bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="share-error">
				{message}
				<Button size="sm" variant="ghost" onclick={() => void run()}>Try again</Button>
			</div>
		{:else if tpl}
			{#if stripped.length}
				<div class="rounded-card border border-border bg-surface p-3" data-testid="share-stripped">
					<p class="flex items-center gap-2 text-label"><Icon name="eye" size={15} class="text-subtle" />Left out of the template</p>
					<ul class="mt-2 flex flex-col gap-1">
						{#each stripped as f, i (i)}
							<li class="text-sm text-fg-2"><span class="font-mono text-xs">{f.field}</span> · {f.reason}</li>
						{/each}
					</ul>
				</div>
			{/if}
			<ShareTemplate
				name={tpl.name}
				look={tpl.manifest.look}
				status={tpl.link_id ? 'shared' : 'draft'}
				{...tpl.url ? { link: tpl.url } : {}}
				memories={tpl.manifest.memories?.length ?? 0}
				connectors={tpl.manifest.connectors?.length ?? 0}
				{busy}
				sharedWith={tpl.shared_with ?? []}
				{teamError}
				onshareteam={shareTeam}
				onunshare={unshare}
				onview={() => (viewSource = { manifest: tpl!.manifest, source: 'file' })}
				oncreatelink={createLink}
				onstop={stop}
				oncopy={() => toast.push('ok', 'Link copied.')}
				class="max-w-none"
			/>
		{/if}
	</div>
{/snippet}

{#if mode === 'inline'}
	{#if open}{@render content()}{/if}
{:else}
	<Modal {open} title="Share {botName} as a template" width="max-w-lg" onclose={() => onclose?.()}>
		{@render content()}
		{#snippet footer()}
			<Button variant="ghost" onclick={() => onclose?.()}>Close</Button>
		{/snippet}
	</Modal>
{/if}

<TemplateInstallFlow source={viewSource} onclose={() => (viewSource = null)} />
