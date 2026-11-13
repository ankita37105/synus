<script lang="ts">
	// Releases: which agent/link bundle the hub serves to servers, with rollback and pin.
	// The hub keeps the last 3 releases. Servers move to the served release when idle.
	import { onMount } from 'svelte';
	import { api, errMessage, releasesApi, type AdminRelease, type SynusNode } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Spinner from '../Spinner.svelte';

	let list = $state<AdminRelease[] | null>(null);
	let nodes = $state<SynusNode[]>([]);
	let loadError = $state('');
	let busy = $state(false);
	let rollingBack = $state(false);
	let pinning = $state<AdminRelease | null>(null);

	async function load() {
		try {
			list = await releasesApi.list();
			loadError = '';
		} catch (e) {
			loadError = errMessage(e);
		}
		try {
			nodes = await api.nodes();
		} catch {
			nodes = []; // counts are a nicety; the list still works
		}
	}
	onMount(() => void load());

	const active = $derived(list?.find((r) => r.active));
	const pinned = $derived(!!active && !active.latest);
	const previous = $derived.by(() => {
		if (!list || !active) return undefined;
		return list[list.indexOf(active) + 1];
	});
	const countFor = (r: AdminRelease) => nodes.filter((n) => n.agent_version === r.agent_version).length;
	const when = (s: number) => new Date(s * 1000).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });

	async function run(fn: () => Promise<unknown>, ok: string) {
		busy = true;
		try {
			await fn();
			toast.ok(ok);
			await load();
		} catch (e) {
			toast.err(e);
		} finally {
			busy = false;
		}
	}
	async function rollback() {
		await run(() => releasesApi.rollback(), 'Rolled back. Servers will update when idle.');
		rollingBack = false;
	}
	async function pin() {
		const r = pinning;
		if (!r) return;
		await run(() => releasesApi.pin(r.id), `Pinned ${r.agent_version}. Servers will update when idle.`);
		pinning = null;
	}
	const unpin = () => run(() => releasesApi.unpin(), 'Unpinned. Servers follow the latest release.');
</script>

{#if loadError}
	<p class="text-sm text-danger" role="alert">{loadError}</p>
{:else if !list}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else if list.length === 0}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No releases yet.</p>
{:else}
	<div class="mb-4 flex flex-wrap items-center gap-2">
		<Button variant="secondary" size="sm" disabled={!previous || busy} onclick={() => (rollingBack = true)}>Roll back to previous</Button>
		{#if pinned}<Button variant="ghost" size="sm" disabled={busy} onclick={unpin}>Unpin</Button>{/if}
		{#if !previous}<span class="text-sm text-muted">There is no earlier release to roll back to.</span>{/if}
	</div>
	<ul class="divide-y divide-border border-y border-border" aria-label="Releases">
		{#each list as r (r.id)}
			<li class="flex items-start gap-3 py-3.5" data-testid="release-row" data-id={r.id}>
				<div class="min-w-0 flex-1">
					<p class="flex flex-wrap items-center gap-2 text-label">
						<span>Agent {r.agent_version}</span>
						<span class="font-normal text-muted">Link {r.link_version}</span>
						{#if r.latest}<Badge>Latest</Badge>{/if}
						{#if r.active}<Badge tone="ok">Current</Badge>{/if}
						{#if r.active && !r.latest}<Badge tone="warn">Pinned</Badge>{/if}
					</p>
					<p class="mt-0.5 text-sm text-muted">
						Added {when(r.added_at)} · {countFor(r)} {countFor(r) === 1 ? 'server' : 'servers'} on this agent version
					</p>
				</div>
				{#if !r.active}
					<Button variant="ghost" size="sm" label="Pin {r.agent_version}" disabled={busy} onclick={() => (pinning = r)}>Pin</Button>
				{/if}
			</li>
		{/each}
	</ul>
{/if}

<ConfirmModal
	open={rollingBack}
	title="Roll back to the previous release?"
	body="Every server will move to {previous?.agent_version ?? 'the previous release'} when it is idle. Servers in the middle of a run finish first. New releases will not be served until you unpin."
	confirmLabel="Roll back"
	danger
	onconfirm={rollback}
	onclose={() => (rollingBack = false)}
/>
<ConfirmModal
	open={!!pinning}
	title="Pin this release?"
	body="Every server will move to {pinning?.agent_version ?? ''} when it is idle, and stay there until you unpin or a newer release is published."
	confirmLabel="Pin release"
	onconfirm={pin}
	onclose={() => (pinning = null)}
/>
