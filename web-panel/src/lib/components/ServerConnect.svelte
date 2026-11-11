<script lang="ts">
	// Add-a-server flow: SSH credentials (or a one-line install command) ->
	// host-key fingerprint confirmation -> live install progress from node_status
	// events -> "verify this server" (pin the agent's public key).
	// SSH credentials are sent once, never stored, and cleared on submit.
	import { onDestroy } from 'svelte';
	import { api, errMessage, type SynusNode } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import VerifyServer from './VerifyServer.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import Textarea from './Textarea.svelte';
	import Segmented from './Segmented.svelte';
	import Icon from './Icon.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		oncomplete?: (node: SynusNode) => void;
		oncancel?: () => void;
		/** pick up an online-but-unverified server (onboarding after a reload) */
		resume?: boolean;
	}
	let { oncomplete, oncancel, resume = false }: Props = $props();

	type Tab = 'ssh' | 'command';
	let tab = $state<Tab>('ssh');
	let stage = $state<'form' | 'confirm' | 'install' | 'verify'>('form');

	let name = $state('');
	let host = $state('');
	let port = $state('22');
	let username = $state('root');
	let authType = $state<'password' | 'key'>('password');
	let password = $state('');
	let privateKey = $state('');
	let passphrase = $state('');
	let busy = $state(false);
	let error = $state('');

	let nodeId = $state<string | null>(null);
	let command = $state('');
	let verified = $state(false);
	let finished = false;

	const node = $derived(nodeId ? app.nodes.find((n) => n.id === nodeId) : undefined);
	const progress = $derived(nodeId ? live.progress[nodeId] : undefined);

	const phases = [
		{ id: 'connecting', label: 'Connecting to your server' },
		{ id: 'installing_deps', label: 'Installing dependencies' },
		{ id: 'installing_agent', label: 'Installing the Synus agent' },
		{ id: 'starting', label: 'Starting the agent' }
	];
	const phaseIdx = $derived(
		node?.status === 'online' ? phases.length : Math.max(0, phases.findIndex((p) => p.id === progress?.phase))
	);

	// Completion + failure are driven by the node record (kept fresh by node_status events).
	// Once the agent is online with a public key, the user must verify its fingerprint.
	$effect(() => {
		if (stage !== 'install' || !node || finished) return;
		if (node.status === 'online' && node.pubkey) {
			finished = true;
			void app.refreshAfterChange().then(() => (stage = 'verify'));
		}
	});

	let resumed = false;
	$effect(() => {
		if (!resume || resumed || stage !== 'form') return;
		const n = app.unverifiedNodes[0];
		if (n) {
			resumed = true;
			finished = true;
			nodeId = n.id;
			stage = 'verify';
		}
	});

	// Safety net if the socket is down: poll the node list while installing.
	let poll: ReturnType<typeof setInterval> | null = null;
	$effect(() => {
		if (stage === 'install' || stage === 'confirm' || stage === 'verify') {
			poll = setInterval(() => void app.refreshNodes().catch(() => {}), 4000);
			return () => poll && clearInterval(poll);
		}
	});
	onDestroy(() => poll && clearInterval(poll));

	function wipeCreds() {
		password = '';
		privateKey = '';
		passphrase = '';
	}

	async function submitSsh(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!host.trim() || !username.trim()) return void (error = 'Enter the host and username.');
		if (authType === 'password' ? !password : !privateKey.trim())
			return void (error = authType === 'password' ? 'Enter the SSH password.' : 'Paste your private key.');
		busy = true;
		try {
			const n = await api.createNode({
				name: name.trim() || host.trim(),
				host: host.trim(),
				port: Number(port) || 22,
				username: username.trim(),
				auth:
					authType === 'password'
						? { type: 'password', password }
						: { type: 'key', private_key: privateKey, ...(passphrase ? { passphrase } : {}) }
			});
			app.upsertNode(n);
			nodeId = n.id;
			stage = 'confirm';
		} catch (err) {
			error = errMessage(err);
		} finally {
			wipeCreds();
			busy = false;
		}
	}

	async function confirm() {
		if (!node) return;
		busy = true;
		error = '';
		try {
			const n = await api.confirmHost(node.id, node.host_fingerprint);
			app.upsertNode(n);
			stage = 'install';
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}

	async function makeCommand(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!name.trim()) return void (error = 'Give this server a name.');
		busy = true;
		try {
			const r = await api.joinToken(name.trim());
			app.upsertNode(r.node);
			nodeId = r.node.id;
			command = r.command;
			stage = 'install';
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}

	async function copyCommand() {
		try {
			await navigator.clipboard.writeText(command);
			toast.ok('Command copied.');
		} catch {
			toast.err('Could not copy. Select the command and copy it manually.');
		}
	}

	async function cancel() {
		if (nodeId) {
			await api.deleteNode(nodeId).catch(() => {});
			pins.unpin(nodeId);
		}
		await app.refreshNodes().catch(() => {});
		nodeId = null;
		command = '';
		verified = false;
		finished = false;
		stage = 'form';
		oncancel?.();
	}
</script>

{#if stage === 'form'}
	<div class="mb-5">
		<Segmented
			label="Connection method"
			value={tab}
			onchange={(v) => ((tab = v), (error = ''))}
			options={[
				{ value: 'ssh', label: 'Connect over SSH' },
				{ value: 'command', label: 'Run one command' }
			]}
		/>
	</div>

	{#if tab === 'ssh'}
		<form class="space-y-4" onsubmit={submitSsh} autocomplete="off">
			<Input label="Name" bind:value={name} placeholder="My VPS" />
			<div class="grid grid-cols-[1fr_88px] gap-3">
				<Input label="Host" bind:value={host} placeholder="203.0.113.10 or vps.example.com" mono />
				<Input label="Port" bind:value={port} placeholder="22" mono />
			</div>
			<Input label="Username" bind:value={username} autocomplete="off" mono />
			<Segmented
				label="Authentication"
				size="sm"
				value={authType}
				onchange={(v) => (authType = v)}
				options={[
					{ value: 'password', label: 'Password' },
					{ value: 'key', label: 'Private key' }
				]}
			/>
			{#if authType === 'password'}
				<Input label="SSH password" type="password" bind:value={password} autocomplete="new-password" />
			{:else}
				<Textarea label="Private key" bind:value={privateKey} rows={5} mono placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" />
				<Input label="Passphrase (if any)" type="password" bind:value={passphrase} autocomplete="new-password" />
			{/if}
			<p class="flex items-start gap-2 text-sm text-muted">
				<Icon name="shield" size={14} class="mt-[3px] text-subtle" />
				<span>Used once to install Synus, held in memory only, and never saved. Prefer not to share it? Use “Run one command”.</span>
			</p>
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<div class="flex gap-2 pt-1">
				<Button type="submit" variant="primary" loading={busy}>Connect</Button>
				{#if oncancel}<Button variant="ghost" onclick={oncancel}>Cancel</Button>{/if}
			</div>
		</form>
	{:else}
		<form class="space-y-4" onsubmit={makeCommand}>
			<Input label="Name" bind:value={name} placeholder="My VPS" hint="Then paste one command into a terminal on your server. You won’t share any SSH credentials." />
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<div class="flex gap-2 pt-1">
				<Button type="submit" variant="primary" loading={busy}>Get install command</Button>
				{#if oncancel}<Button variant="ghost" onclick={oncancel}>Cancel</Button>{/if}
			</div>
		</form>
	{/if}
{:else if stage === 'confirm' && node}
	<div class="space-y-4">
		<p class="text-base">
			Synus reached <span class="font-mono text-sm" style="letter-spacing:0">{node.host}:{node.port}</span>. Check that this
			host key fingerprint matches your server before continuing.
		</p>
		<div class="rounded-lg border border-border-strong bg-surface p-4">
			<p class="eyebrow mb-1.5">SHA256 fingerprint</p>
			<p class="break-all font-mono text-sm" style="letter-spacing:0">{node.host_fingerprint}</p>
		</div>
		<p class="text-sm text-muted">
			On the server, run
			<code class="rounded-sm border border-border bg-surface px-1.5 py-0.5 font-mono text-xs" style="letter-spacing:0">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</code>
			or look it up in your provider’s console.
		</p>
		<label class="flex cursor-pointer items-center gap-2.5 text-label font-normal">
			<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={verified} />
			It matches. Trust this server.
		</label>
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		<div class="flex gap-2">
			<Button variant="primary" disabled={!verified} loading={busy} onclick={confirm}>Trust and install</Button>
			<Button variant="ghost" onclick={cancel}>Cancel</Button>
		</div>
	</div>
{:else if stage === 'verify' && node}
	<div class="space-y-4">
		<p class="flex items-center gap-2 text-label text-done"><Icon name="check" size={15} /> {node.name} is online</p>
		<VerifyServer {node} changed={pins.stateOf(node) === 'mismatch'} onpinned={() => oncomplete?.(node)} />
		<Button variant="ghost" size="sm" onclick={cancel}>Remove this server</Button>
	</div>
{:else if stage === 'install'}
	<div class="space-y-5">
		{#if command}
			<div>
				<p class="text-base">Run this on your server as a user with sudo. It expires in 30 minutes and works once.</p>
				<div class="mt-3 flex items-start gap-2 rounded-lg border border-border-strong bg-surface p-3">
					<code class="min-w-0 flex-1 break-all font-mono text-[12.5px] leading-relaxed" style="letter-spacing:0">{command}</code>
					<Button variant="secondary" size="sm" icon label="Copy command" onclick={copyCommand}><Icon name="copy" size={14} /></Button>
				</div>
			</div>
		{/if}

		{#if node?.status === 'error'}
			<div class="rounded-lg border border-border-strong p-4">
				<p class="flex items-center gap-2 text-label"><Dot state="error" /> The install didn’t finish</p>
				{#if progress?.log.length}<p class="mt-1 text-sm text-muted">Last message: {progress.log[progress.log.length - 1]}</p>{/if}
				<Button variant="secondary" size="sm" class="mt-3" onclick={cancel}>Start over</Button>
			</div>
		{:else}
			<ol class="space-y-2.5">
				{#each phases as p, i (p.id)}
					<li class="flex items-center gap-3 text-base {i > phaseIdx ? 'text-subtle' : i === phaseIdx ? 'text-fg' : 'text-muted'}">
						<span class="flex w-4 justify-center">
							{#if i < phaseIdx}<Icon name="check" size={15} class="text-done" />
							{:else if i === phaseIdx}<Dot state="running" />
							{:else}<Dot state="idle" size={6} pulse={false} />{/if}
						</span>
						{p.label}
					</li>
				{/each}
			</ol>
			{#if command && !progress}
				<p class="text-sm text-muted">Waiting for your server to check in…</p>
			{/if}
			{#if progress?.log.length}
				<pre class="max-h-40 overflow-auto rounded-lg border border-border bg-surface px-3.5 py-3 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0">{progress.log.slice(-8).join('\n')}</pre>
			{/if}
			{#if node?.status === 'online'}
				<p class="flex items-center gap-2 text-label text-done"><Icon name="check" size={15} /> {node.name} is online</p>
			{/if}
			<Button variant="ghost" size="sm" onclick={cancel}>Cancel</Button>
		{/if}
	</div>
{/if}
