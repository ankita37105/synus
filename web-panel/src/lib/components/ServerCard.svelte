<script lang="ts">
	import { api, installErrorText } from '$lib/api';
	import type { Secret, SynusNode } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import { ago } from '$lib/util/time';
	import Dot from './Dot.svelte';
	import Button from './Button.svelte';
	import Icon from './Icon.svelte';
	import VerifyServer from './VerifyServer.svelte';
	import ServerRouting from './ServerRouting.svelte';
	import CapacityBar, { capacityOf } from './CapacityBar.svelte';

	interface Props {
		node: SynusNode;
		onremove: () => void;
		onaddsecret: (secret: Secret) => void;
		/** re-run the install: retry a failed one, or repair a broken server */
		onretry?: (kind: 'retry' | 'repair') => void;
	}
	let { node, onremove, onaddsecret, onretry }: Props = $props();

	const nx = $derived(node);
	const failed = $derived(node.status === 'error' || (node.status === 'online' && nx.agent_ok === false) ? installErrorText(nx.install_error) : null);
	// online, but the agent itself is down (or was never installed)
	const agentDown = $derived(node.status === 'online' && nx.agent_ok === false);
	const updateFailed = $derived(Object.entries(nx.update_failed ?? {}));

	const online = $derived(node.status === 'online');
	const capacity = $derived(online ? capacityOf(node) : null);
	const dot = $derived(
		online ? (agentDown ? 'waiting' : 'done') : node.status === 'error' ? 'error' : node.status === 'offline' ? 'idle' : 'waiting'
	);
	const label = $derived(
		agentDown
			? 'Agent down'
			: {
					online: 'Online',
					offline: 'Offline',
					error: 'Install failed',
					installing: 'Installing',
					updating: 'Updating',
					pending_host_confirm: 'Waiting for host key'
				}[node.status]
	);
	const r = $derived(node.resources);
	const bars = $derived(
		r
			? [
					{ k: 'CPU', pct: r.cpu_pct, text: `${Math.round(r.cpu_pct)}%` },
					{
						k: 'Memory',
						pct: r.mem_total_mb ? (r.mem_used_mb / r.mem_total_mb) * 100 : 0,
						text: `${(r.mem_used_mb / 1024).toFixed(1)} / ${(r.mem_total_mb / 1024).toFixed(1)} GB`
					},
					{
						k: 'Disk',
						pct: r.disk_total_gb ? (r.disk_used_gb / r.disk_total_gb) * 100 : 0,
						text: `${Math.round(r.disk_used_gb)} / ${Math.round(r.disk_total_gb)} GB`
					}
				]
			: []
	);
	const pin = $derived(pins.stateOf(node));
	// Secrets can only be added to a server whose key the user has verified.
	// A model key stored on Synus ("hub") is never sealed to a server: every server uses it through the
	// hub LLM proxy, so it is never "missing" here.
	const missing = $derived(
		online && pin === 'pinned'
			? app.secrets.filter(
					(s) =>
						!s.nodes.includes(node.id) &&
						!(s.kind === 'model' && (s.meta as { storage?: string }).storage === 'hub')
				)
			: []
	);
	let updating = $state(false);

	async function update() {
		updating = true;
		try {
			await api.updateNode(node.id);
			toast.info('Updating the agent. This takes a moment.');
		} catch (e) {
			toast.err(e);
		} finally {
			updating = false;
		}
	}
</script>

<article class="rise rounded-xl border border-border p-5" aria-label={node.name}>
	<div class="flex items-start gap-3">
		<span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="server" size={18} /></span>
		<div class="min-w-0 flex-1">
			<h3 class="truncate text-base font-medium leading-tight"><a href="/servers/{node.id}" class="hover:underline">{node.name}</a></h3>
			<p class="truncate font-mono text-xs text-subtle" style="letter-spacing:0">{node.host || 'joined via install command'}{node.host ? `:${node.port}` : ''}</p>
		</div>
		<span class="inline-flex items-center gap-2 text-sm {online && !agentDown ? 'text-fg' : 'text-muted'}" data-testid="server-status">
			<Dot state={dot} pulse={node.status === 'installing' || node.status === 'updating'} />
			{label}
		</span>
	</div>

	{#if capacity}
		<p class="mt-3 pl-[52px]" data-testid="server-capacity"><CapacityBar {capacity} compact /></p>
	{/if}

	{#if node.status === 'error' || failed}
		<div class="mt-4 rounded-lg border border-border-strong p-3.5" data-testid="card-install-error">
			<p class="text-sm">{failed?.text ?? 'The install didn’t finish.'}</p>
			{#if nx.install_log_tail}
				<details class="mt-2">
					<summary class="cursor-pointer text-xs text-muted">Install log</summary>
					<pre class="mt-2 max-h-40 overflow-auto rounded-md border border-border bg-surface px-3 py-2 font-mono text-[11.5px] leading-relaxed text-muted" style="letter-spacing:0">{nx.install_log_tail.split('\n').slice(-30).join('\n')}</pre>
				</details>
			{/if}
			{#if onretry}
				<div class="mt-2.5 flex gap-2">
					{#if node.status === 'error'}
						<Button variant="primary" size="sm" onclick={() => onretry('retry')}>Retry install</Button>
					{/if}
					{#if node.host && (online || node.status === 'offline' || agentDown)}
						<Button variant="secondary" size="sm" onclick={() => onretry('repair')}>Repair</Button>
					{/if}
				</div>
			{/if}
		</div>
	{/if}

	{#if bars.length}
		<div class="mt-5 grid gap-3.5">
			{#each bars as b (b.k)}
				<div>
					<div class="mb-1.5 flex justify-between text-xs">
						<span class="text-muted">{b.k}</span>
						<span class="tabular-nums text-subtle">{b.text}</span>
					</div>
					<div class="h-1 overflow-hidden rounded-full bg-raised" role="progressbar" aria-label={b.k} aria-valuenow={Math.round(b.pct)} aria-valuemin="0" aria-valuemax="100">
						<div class="h-full rounded-full transition-[width] duration-500 ease-out" style="width:{Math.min(100, Math.max(2, b.pct))}%;background:{b.pct > 85 ? 'var(--st-error)' : b.pct > 65 ? 'var(--st-waiting)' : 'var(--text)'};opacity:{b.pct > 65 ? 1 : 0.75}"></div>
					</div>
				</div>
			{/each}
		</div>
	{:else if node.status !== 'error'}
		<p class="mt-5 text-sm text-subtle">{online ? 'Waiting for the first health report…' : 'No resource data yet.'}</p>
	{/if}

	{#if updateFailed.length}
		<p class="mt-4 flex items-start gap-2 text-sm text-muted" data-testid="update-failed">
			<Icon name="alert" size={14} class="mt-[3px] text-subtle" />
			<span>
				{#each updateFailed as [comp, ver], i (comp)}{i ? ' ' : ''}Updating the {comp} to v{ver} failed, so it went back to the previous version.{/each}
				Synus tries again with the next version.
			</span>
		</p>
	{/if}

	{#if node.status !== 'installing' && node.status !== 'pending_host_confirm'}<ServerRouting {node} />{/if}

	<div class="mt-5 flex items-center justify-between gap-3 border-t border-border pt-4 text-xs text-subtle">
		<span>
			{node.agent_version ? `Agent v${node.agent_version}` : 'Agent not installed'} · {online ? 'seen just now' : `seen ${ago(node.last_seen)}`}{#if pin === 'pinned'}
				· <span class="inline-flex items-center gap-1 text-muted" data-testid="verified"><Icon name="shield" size={11} /> Verified</span>{/if}
		</span>
		<span class="flex items-center gap-1">
			<Button variant="ghost" size="sm" label="Details for {node.name}" href="/servers/{node.id}">Details</Button>
			{#if online}<Button variant="ghost" size="sm" label="Update {node.name}" loading={updating} onclick={update}>Update</Button>{/if}
			<Button variant="ghost" size="sm" label="Remove {node.name}" onclick={onremove}>Remove</Button>
		</span>
	</div>

	{#if pin === 'mismatch'}
		<div class="mt-4"><VerifyServer {node} changed /></div>
	{:else if pin === 'unverified'}
		<div class="mt-4"><VerifyServer {node} /></div>
	{/if}

	{#if missing.length}
		<div class="mt-4 rounded-lg border border-border bg-surface p-3.5">
			<p class="flex items-center gap-2 text-sm"><Icon name="lock" size={14} class="text-subtle" /> {missing.length === 1 ? '1 secret isn’t' : `${missing.length} secrets aren’t`} on this server yet</p>
			<ul class="mt-2 space-y-1">
				{#each missing as s (s.id)}
					<li class="flex items-center justify-between gap-3">
						<span class="min-w-0 truncate text-sm text-muted">{s.label} <span class="text-subtle">· {s.kind === 'model' ? 'model key' : 'login'}</span></span>
						<Button variant="secondary" size="sm" onclick={() => onaddsecret(s)}>Add to this server</Button>
					</li>
				{/each}
			</ul>
		</div>
	{/if}
</article>
