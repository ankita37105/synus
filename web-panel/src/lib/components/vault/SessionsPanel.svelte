<script lang="ts">
	// Saved login sessions per site and per server: how fresh each one is, refresh it, or forget it everywhere.
	import { onMount } from 'svelte';
	import { errMessage } from '$lib/api/client';
	import { pvault, type PvSessionHealth } from '$lib/api/pvault';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import { groupSessions, refreshErrorText, STATUS_LABEL, type SiteGroup } from '$lib/vault/sessions';
	import { vault } from '$lib/vault/vault.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Spinner from '../Spinner.svelte';

	let health = $state<PvSessionHealth[]>([]);
	let loaded = $state(false);
	let error = $state('');
	let starting = $state<Record<string, boolean>>({});
	let forgetting = $state<SiteGroup | null>(null);

	const groups = $derived(groupSessions(health, vault.items));
	const anyRunning = $derived(groups.some((g) => g.refreshing));
	const tone = { fresh: 'ok', expiring: 'warn', expired: 'err' } as const;

	async function load() {
		try {
			health = await pvault.listSessions();
			error = '';
		} catch (e) {
			error = errMessage(e);
		} finally {
			loaded = true;
		}
	}
	onMount(() => void load());

	// While a refresh is running, look again every 20 seconds (only when this page is visible).
	$effect(() => {
		if (!anyRunning) return;
		const t = setInterval(() => {
			if (typeof document === 'undefined' || document.visibilityState === 'visible') void load();
		}, 20_000);
		return () => clearInterval(t);
	});

	async function refresh(g: SiteGroup) {
		if (!g.login || !g.origin) return;
		starting[g.blind] = true;
		try {
			const r = await pvault.refreshSession({ blind_site: g.blind, origin: g.origin, label: g.login.label });
			toast.ok(`Refreshing the login on ${r.node_name || 'your server'}.`);
			await load();
		} catch (e) {
			const err = e as { status?: number; code?: string; message?: string; data?: Record<string, unknown> };
			toast.err(refreshErrorText(err));
		} finally {
			starting[g.blind] = false;
		}
	}

	async function forget() {
		const g = forgetting;
		if (!g) return;
		try {
			for (const i of g.sessionItems) await vault.remove(i);
			await pvault.forgetSession(g.blind);
			toast.ok('Session forgotten on all your servers.');
			forgetting = null;
			await load();
		} catch (e) {
			toast.err(errMessage(e));
			await load();
		}
	}
</script>

<div data-testid="vault-sessions-health">
	{#if !loaded}
		<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
	{:else if error}
		<p class="text-sm text-danger" role="alert">{error}</p>
		<div class="mt-2"><Button size="sm" onclick={load}>Try again</Button></div>
	{:else if groups.length}
		<ul class="divide-y divide-border border-y border-border">
			{#each groups as g (g.blind)}
				<li class="py-3.5" data-testid="session-site">
					<div class="flex flex-wrap items-start gap-3">
						<div class="min-w-0 flex-1">
							<p class="truncate text-label">{g.name}</p>
							{#if g.origin}<p class="truncate text-sm text-subtle">{g.origin.replace('https://', '')}</p>{/if}
						</div>
						<div class="flex shrink-0 items-center gap-1">
							<Button size="sm" variant="ghost" disabled={!g.canRefresh || g.refreshing} loading={starting[g.blind]} onclick={() => refresh(g)} label="Refresh {g.name} now">Refresh now</Button>
							<Button size="sm" variant="ghost" onclick={() => (forgetting = g)} label="Forget session for {g.name}">Forget session</Button>
						</div>
					</div>
					<ul class="mt-2 space-y-1.5">
						{#each g.servers as s (s.node_id)}
							<li class="flex flex-wrap items-center gap-2 text-sm">
								<span class="text-muted">{s.node_name}</span>
								<Badge tone={tone[s.status] ?? 'neutral'}>{STATUS_LABEL[s.status] ?? s.status}</Badge>
								{#if s.refresh?.state === 'running'}<Badge tone="accent">Refreshing...</Badge>{/if}
								{#if s.refresh?.state === 'failed'}<span class="text-subtle">Couldn't refresh - open it once yourself</span>{/if}
								{#if s.captured_at}<span class="text-xs text-subtle">saved {ago(s.captured_at)}</span>{/if}
							</li>
						{/each}
					</ul>
					{#if !g.canRefresh}
						<p class="mt-1.5 text-xs text-subtle">{g.known ? 'Add the password to this site’s login to let Synus refresh it for you.' : 'Synus can’t refresh this one because no login for it is in your vault.'}</p>
					{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">None of your servers are holding a saved session yet.</p>
	{/if}
</div>

<ConfirmModal
	open={!!forgetting}
	title="Forget {forgetting?.name ?? 'this session'}?"
	body="This deletes the saved session for this site on all your servers. Your login stays in your vault, and you will be signed in again the next time it is needed."
	confirmLabel="Forget session"
	danger
	onconfirm={forget}
	onclose={() => (forgetting = null)}
/>
