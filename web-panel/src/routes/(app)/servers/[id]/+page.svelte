<script lang="ts">
	// One server: health, versions (and whether they lag behind), the last install's result with
	// Retry / Repair, the agent's logs, and restarting the agent.
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { api, errMessage, installErrorText, request, ApiError, type NodeLogs } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import AddServerModal from '$lib/components/AddServerModal.svelte';
	import VerifyServer from '$lib/components/VerifyServer.svelte';
	import CapacityBar, { capacityOf } from '$lib/components/CapacityBar.svelte';
	import { live } from '$lib/state/live.svelte';

	const id = $derived(page.params.id ?? '');
	const node = $derived(app.nodes.find((n) => n.id === id));
	const nx = $derived(node);
	const online = $derived(node?.status === 'online');
	const failure = $derived(installErrorText(nx?.install_error));
	const pin = $derived(node ? pins.stateOf(node) : 'unverified');
	const capacity = $derived(capacityOf(node));
	// Tasks the link holds in its queue because every run slot on this server is taken.
	const queuedHere = $derived(Object.values(live.tasks).filter((t) => t.node_id === id && t.status === 'queued'));
	const threadTitle = (threadId: string) => app.threads.find((t) => t.id === threadId)?.title || 'Untitled chat';

	const statusText: Record<string, string> = {
		online: 'Online',
		offline: 'Offline',
		error: 'Install failed',
		installing: 'Installing',
		updating: 'Updating',
		pending_host_confirm: 'Waiting for host key'
	};
	const agentHealth = $derived(
		!nx || !online ? 'Not connected' : nx.agent_ok === false ? 'Down' : nx.agent_ok === true ? 'Running' : 'Not reported'
	);

	// ---- versions ----
	let hubVersion = $state('');
	$effect(() => {
		void request<{ version?: string }>('/api/health', { anonymous: true })
			.then((r) => (hubVersion = r?.version ?? ''))
			.catch(() => {});
	});
	const updateFailed = $derived(Object.entries(nx?.update_failed ?? {}));
	// The link reports what it can do; one without "diagnostics" (or without a version at all) is older.
	const oldLink = $derived(!!nx && online && (!nx.link_version || (!!nx.caps && !nx.caps.includes('diagnostics'))));
	const opts = $derived(
		Object.entries({
			with_docker: 'Docker',
			with_browser: 'Browser libraries',
			no_swap: 'No swapfile'
		})
			.filter(([k]) => nx?.install_opts?.[k as keyof NonNullable<typeof nx.install_opts>])
			.map(([, v]) => v)
	);

	let updating = $state(false);
	async function update() {
		if (!node) return;
		updating = true;
		try {
			await api.updateNode(node.id);
			toast.info('Updating. This takes a moment; running tasks finish first.');
		} catch (e) {
			toast.err(e);
		} finally {
			updating = false;
		}
	}

	// ---- logs ----
	let logs = $state<NodeLogs | null>(null);
	let logsError = $state('');
	let logsBusy = $state(false);
	let logTab = $state('agent');
	const logNames = $derived(logs ? Object.keys(logs.logs) : []);
	const logText = $derived(logs?.logs[logTab] ?? '');
	const LOG_LABELS: Record<string, string> = { agent: 'Agent', link: 'Link', apply: 'Updates', install: 'Install' };

	async function loadLogs() {
		if (!node) return;
		logsBusy = true;
		logsError = '';
		try {
			logs = await api.nodeLogs(node.id);
			if (!logs.logs[logTab]) logTab = Object.keys(logs.logs)[0] ?? 'agent';
		} catch (e) {
			logs = null;
			logsError =
				e instanceof ApiError && (e.code === 'not_implemented' || e.status === 501)
					? 'This server runs an older Synus link that can’t send logs. Update it first.'
					: e instanceof ApiError && e.code === 'node_offline'
						? `${node.name} isn’t connected, so its logs can’t be read right now.`
						: errMessage(e);
		} finally {
			logsBusy = false;
		}
	}
	async function copyLogs() {
		try {
			await navigator.clipboard.writeText(logText);
			toast.ok('Log copied.');
		} catch {
			toast.err('Could not copy. Select the text and copy it manually.');
		}
	}

	// ---- accept delegations ----
	let acceptOverride = $state<boolean | null>(null);
	const accepts = $derived(acceptOverride ?? !(nx?.install_opts as { no_delegations?: boolean } | undefined)?.no_delegations);
	let acceptBusy = $state(false);
	async function setAccept(v: boolean) {
		acceptBusy = true;
		try {
			await api.setAcceptDelegations(id, v);
			acceptOverride = v;
		} catch (e) {
			toast.err(errMessage(e));
		} finally {
			acceptBusy = false;
		}
	}

	// ---- restart ----
	let confirmRestart = $state(false);
	let restartResult = $state<{ ok: boolean; text: string } | null>(null);
	async function restart() {
		if (!node) return;
		try {
			const r = await api.restartNode(node.id);
			restartResult = r.ok
				? { ok: true, text: `Agent restarted ${new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}.` }
				: { ok: false, text: r.error || 'The agent didn’t restart.' };
			if (r.ok) toast.ok('Restarting the agent.');
			confirmRestart = false;
		} catch (e) {
			restartResult = { ok: false, text: errMessage(e) };
			confirmRestart = false;
		}
	}

	// ---- retry / repair / remove ----
	let redo = $state<'retry' | 'repair' | null>(null);
	let removing = $state(false);
	async function remove() {
		if (!node) return;
		try {
			await api.deleteNode(node.id);
			pins.unpin(node.id);
			await app.refreshAfterChange();
			toast.ok(`${node.name} removed. Synus uninstalls itself if the server is online.`);
			void goto('/servers');
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<svelte:head><title>{node ? node.name : 'Server'} · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<a href="/servers" class="mb-3 inline-flex items-center gap-1 text-sm text-muted hover:text-fg">← Servers</a>
	{#if !app.dataLoaded}
		<div class="flex justify-center py-20 text-subtle"><Spinner size={18} /></div>
	{:else if !node || !nx}
		<EmptyState icon="server" title="Server not found" body="It may have been removed.">
			<Button href="/servers" variant="secondary" size="sm">All servers</Button>
		</EmptyState>
	{:else}
		<header class="mb-8 flex flex-wrap items-start justify-between gap-4">
			<div class="min-w-0">
				<h1 class="truncate text-[26px] font-semibold leading-tight tracking-tighter">{node.name}</h1>
				<p class="mt-1 font-mono text-xs text-subtle" style="letter-spacing:0">
					{node.host ? `${node.host}:${node.port}` : 'joined via install command'}{nx.os ? ` · ${nx.os}` : ''}{nx.arch ? ` · ${nx.arch}` : ''}
				</p>
			</div>
			<span class="inline-flex items-center gap-2 text-sm" data-testid="detail-status">
				<Dot state={online ? (nx.agent_ok === false ? 'waiting' : 'done') : node.status === 'error' ? 'error' : node.status === 'offline' ? 'idle' : 'waiting'} pulse={node.status === 'installing' || node.status === 'updating'} />
				{statusText[node.status]}
			</span>
		</header>

		{#if pin !== 'pinned' && online && node.pubkey}
			<div class="mb-6"><VerifyServer {node} changed={pin === 'mismatch'} /></div>
		{/if}

		<!-- health -->
		<section class="mb-6 rounded-xl border border-border p-5" aria-label="Health">
			<h2 class="text-label">Health</h2>
			<dl class="mt-3 grid grid-cols-[140px_1fr] gap-y-2 text-sm">
				<dt class="text-muted">Agent</dt>
				<dd data-testid="agent-health" class={nx.agent_ok === false && online ? 'text-danger' : ''}>{agentHealth}</dd>
				<dt class="text-muted">Last seen</dt>
				<dd>{online ? 'just now' : ago(node.last_seen)}</dd>
				{#if capacity}
					<dt class="text-muted">Capacity</dt>
					<dd><CapacityBar {capacity} /></dd>
				{/if}
				{#if node.resources}
					<dt class="text-muted">Resources</dt>
					<dd class="tabular-nums">
						CPU {Math.round(node.resources.cpu_pct)}% · Memory {(node.resources.mem_used_mb / 1024).toFixed(1)} / {(node.resources.mem_total_mb / 1024).toFixed(1)} GB · Disk {Math.round(node.resources.disk_used_gb)} / {Math.round(node.resources.disk_total_gb)} GB
					</dd>
				{/if}
			</dl>
			{#if queuedHere.length}
				<ul class="mt-4 space-y-1 text-sm" aria-label="Waiting tasks" data-testid="queued-tasks">
					{#each queuedHere.slice(0, 20) as t (t.id)}
						<li class="flex min-w-0 items-center gap-2">
							<Dot state="waiting" size={7} />
							<a href="/chat/{t.thread_id}" class="truncate hover:underline">{t.title || threadTitle(t.thread_id)}</a>
							<span class="shrink-0 text-muted">· Waiting for a free slot on {node.name}</span>
						</li>
					{/each}
					{#if queuedHere.length > 20}<li class="meta">and {queuedHere.length - 20} more waiting</li>{/if}
				</ul>
			{/if}
			<div class="mt-4 flex flex-wrap items-center gap-2">
				<Button variant="secondary" size="sm" disabled={!online} onclick={() => (confirmRestart = true)}><Icon name="retry" size={14} /> Restart agent</Button>
				<Button variant="ghost" size="sm" href="/servers/{node.id}/agent">Manage agent</Button>
				{#if restartResult}
					<span class="text-sm {restartResult.ok ? 'text-done' : 'text-danger'}" role="status" data-testid="restart-result">{restartResult.text}</span>
				{/if}
			</div>
			<label class="mt-4 flex items-start gap-2 text-sm">
				<input
					type="checkbox"
					class="mt-[3px]"
					data-testid="accept-delegations"
					checked={accepts}
					disabled={acceptBusy}
					onchange={(e) => void setAccept(e.currentTarget.checked)}
				/>
				<span>
					Accept work from my other servers
					<span class="block text-muted">Turn off to stop your other servers from handing tasks to this one.</span>
				</span>
			</label>
		</section>

		<!-- versions -->
		<section class="mb-6 rounded-xl border border-border p-5" aria-label="Versions">
			<div class="flex items-center justify-between gap-3">
				<h2 class="text-label">Versions</h2>
				{#if online}<Button variant="secondary" size="sm" loading={updating || node.status === 'updating'} onclick={update}>Update now</Button>{/if}
			</div>
			<dl class="mt-3 grid grid-cols-[140px_1fr] gap-y-2 text-sm" data-testid="versions">
				<dt class="text-muted">Agent</dt>
				<dd class="font-mono" style="letter-spacing:0">{node.agent_version ? `v${node.agent_version}` : 'not installed'}</dd>
				<dt class="text-muted">Link</dt>
				<dd class="font-mono" style="letter-spacing:0">{nx.link_version ? `v${nx.link_version}` : 'not reported'}</dd>
				{#if hubVersion}
					<dt class="text-muted">Synus</dt>
					<dd class="font-mono" style="letter-spacing:0">{hubVersion}</dd>
				{/if}
			</dl>
			{#if node.status === 'updating'}
				<p class="mt-3 text-sm text-muted">Updating now. Running tasks finish first.</p>
			{/if}
			{#if updateFailed.length}
				<div class="mt-3 space-y-1 text-sm" data-testid="update-result">
					{#each updateFailed as [comp, ver] (comp)}
						<p class="flex items-start gap-2"><Icon name="alert" size={14} class="mt-[3px] text-subtle" /> Updating the {comp} to v{ver} failed, so it went back to the previous version. Synus tries again with the next version.</p>
					{/each}
				</div>
			{/if}
			{#if oldLink}
				<p class="mt-3 text-sm text-muted" data-testid="old-link">This server runs an older Synus link. Update it to get logs, restart and the newest features.</p>
			{/if}
		</section>

		<!-- install -->
		<section class="mb-6 rounded-xl border border-border p-5" aria-label="Install">
			<h2 class="text-label">Install</h2>
			{#if failure}
				<p class="mt-2 text-sm" data-testid="detail-install-error">{failure.text}</p>
				{#if failure.code}<p class="mt-0.5 font-mono text-xs text-subtle" style="letter-spacing:0">{failure.code}</p>{/if}
			{:else}
				<p class="mt-2 text-sm text-muted">
					{node.status === 'installing' ? 'Installing now.' : nx.install_phase === 'done' || online ? 'Installed.' : 'No install report yet.'}
				</p>
			{/if}
			{#if opts.length}<p class="mt-2 text-sm text-muted">Options: {opts.join(', ')}</p>{/if}
			{#if nx.install_log_tail}
				<details class="mt-3" open={!!failure}>
					<summary class="cursor-pointer text-sm text-muted">Install log</summary>
					<pre class="mt-2 max-h-64 overflow-auto rounded-md border border-border bg-surface px-3 py-2.5 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0">{nx.install_log_tail}</pre>
				</details>
			{/if}
			<div class="mt-4 flex flex-wrap gap-2">
				{#if node.status === 'error'}<Button variant="primary" size="sm" onclick={() => (redo = 'retry')}>Retry install</Button>{/if}
				{#if node.host && node.status !== 'installing' && node.status !== 'pending_host_confirm'}
					<Button variant="secondary" size="sm" onclick={() => (redo = 'repair')}>Repair</Button>
				{/if}
			</div>
		</section>

		<!-- logs -->
		<section class="mb-6 rounded-xl border border-border p-5" aria-label="Logs">
			<div class="flex items-center justify-between gap-3">
				<h2 class="text-label">Logs</h2>
				<div class="flex gap-1">
					{#if logs}<Button variant="ghost" size="sm" onclick={copyLogs}>Copy</Button>{/if}
					<Button variant="secondary" size="sm" loading={logsBusy} disabled={!online} onclick={loadLogs}>{logs ? 'Refresh' : 'Load logs'}</Button>
				</div>
			</div>
			<p class="mt-1 text-sm text-muted">Recent output from the agent and the Synus link on this server. Keys and tokens are removed before they leave the server.</p>
			{#if logsError}<p class="mt-3 text-sm text-danger" role="alert">{logsError}</p>{/if}
			{#if logs}
				{#if logNames.length > 1}
					<div class="mt-3">
						<Segmented label="Log" size="sm" value={logTab} onchange={(v) => (logTab = v)} options={logNames.map((n) => ({ value: n, label: LOG_LABELS[n] ?? n }))} />
					</div>
				{/if}
				<pre class="mt-3 max-h-96 overflow-auto rounded-md border border-border bg-surface px-3 py-2.5 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0" data-testid="node-logs">{logText || 'Nothing logged yet.'}</pre>
				{#if logs.truncated}<p class="mt-1 text-xs text-subtle">Only the most recent lines are shown.</p>{/if}
			{/if}
		</section>

		<div class="flex justify-end">
			<Button variant="ghost" size="sm" onclick={() => (removing = true)}>Remove server</Button>
		</div>

		<ConfirmModal
			open={confirmRestart}
			title="Restart the agent on {node.name}?"
			body="A task running on this server stops. The agent is back in a few seconds."
			confirmLabel="Restart agent"
			onconfirm={restart}
			onclose={() => (confirmRestart = false)}
		/>
		<ConfirmModal
			open={removing}
			title="Remove {node.name}?"
			body="Your agent stops working there and Synus uninstalls itself from the server if it's online. Keys stored for this server are deleted from it. Files the agent created are left untouched."
			confirmLabel="Remove server"
			danger
			onconfirm={remove}
			onclose={() => (removing = false)}
		/>
		<AddServerModal open={!!redo} target={redo ? { node, kind: redo } : null} onclose={() => (redo = null)} />
	{/if}
</div>
