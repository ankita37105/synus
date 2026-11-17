<script lang="ts">
	// Add-a-server flow: SSH credentials (or a one-line install command) + install options ->
	// host-key fingerprint confirmation -> live install progress from node_status events (with the
	// persisted error and log tail when it fails, and Retry) -> "verify this server" (pin the
	// agent's public key) -> put a model key on it.
	// Also re-runs the install on an existing server (`target`: retry a failed install, repair one).
	// SSH credentials are sent once, never stored, and cleared on submit.
	import { onDestroy, onMount } from 'svelte';
	import { signKeyFingerprint, withVaultFp } from '$lib/vault/trust';
	import { api, errMessage, installErrorText, type NodeAuth, type Secret, type SynusNode } from '$lib/api';
	import type { InstallOpts } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { pins } from '$lib/state/pins.svelte';
	import { ms } from '$lib/util/time';
	import VerifyServer from './VerifyServer.svelte';
	import SecretValueModal from './SecretValueModal.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';
	import Textarea from './Textarea.svelte';
	import Segmented from './Segmented.svelte';
	import Icon from './Icon.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		oncomplete?: (node: SynusNode) => void;
		oncancel?: () => void;
		/** pick up the server this browser was connecting (onboarding after a reload) */
		resume?: boolean;
		/** re-run the install on an existing server */
		target?: { node: SynusNode; kind: 'retry' | 'repair' } | null;
		/** after verifying, offer to put a model key on the server */
		keyStep?: boolean;
	}
	let { oncomplete, oncancel, resume = false, target = null, keyStep = true }: Props = $props();

	/** the server this browser is connecting, so a reload resumes the right one */
	const CONNECTING = 'synus.connecting';
	const remember = (id: string | null) => {
		try {
			if (id) sessionStorage.setItem(CONNECTING, id);
			else sessionStorage.removeItem(CONNECTING);
		} catch {
			/* storage unavailable */
		}
	};
	const remembered = () => {
		try {
			return sessionStorage.getItem(CONNECTING);
		} catch {
			return null;
		}
	};

	type Tab = 'ssh' | 'command';
	let tab = $state<Tab>('ssh');
	let stage = $state<'form' | 'confirm' | 'install' | 'verify' | 'key'>('form');

	// A retry inside this flow (after a failed install) reuses the same form.
	let again = $state<{ node: SynusNode; kind: 'retry' | 'repair' } | null>(null);
	const redo = $derived(again ?? target);

	let name = $state('');
	let host = $state('');
	let port = $state('22');
	let username = $state('root');
	let authType = $state<'password' | 'key'>('password');
	let password = $state('');
	let privateKey = $state('');
	let passphrase = $state('');
	let sudoPassword = $state('');
	let opts = $state<Required<InstallOpts>>({ with_docker: false, with_browser: false, no_swap: false });
	let busy = $state(false);
	let error = $state('');

	let nodeId = $state<string | null>(null);
	let command = $state('');
	// With an unlocked Private Vault the command pins this server to the user's vault signing key (--vault-fp).
	let vaultFp = $state('');
	onMount(() => void signKeyFingerprint().then((f) => (vaultFp = f)));
	const shownCommand = $derived(withVaultFp(command, vaultFp));
	let verified = $state(false);
	let finished = false;
	let addKey = $state<Secret | null>(null);

	const node = $derived(nodeId ? app.nodes.find((n) => n.id === nodeId) : undefined);
	const nx = $derived(node);
	const progress = $derived(nodeId ? live.progress[nodeId] : undefined);
	const failure = $derived(nx?.status === 'error' ? (installErrorText(nx.install_error) ?? { code: '', text: 'The install didn’t finish.' }) : null);
	const logTail = $derived(nx?.install_log_tail || progress?.log.join('\n') || '');
	const isRoot = $derived(username.trim() === 'root');
	const sshTarget = $derived(!redo || !!redo.node.host);

	const phases = [
		{ id: 'connecting', label: 'Connecting to your server' },
		{ id: 'installing_deps', label: 'Installing dependencies' },
		{ id: 'installing_agent', label: 'Installing the Synus agent' },
		{ id: 'starting', label: 'Starting the agent' },
		{ id: 'connecting_hub', label: 'Connecting to Synus' },
		{ id: 'done', label: 'Done' }
	];
	const phase = $derived(progress?.phase ?? nx?.install_phase ?? '');
	const phaseIdx = $derived(
		nx?.status === 'online' && nx.pubkey
			? phases.length
			: phase === 'done'
				? 4 // the installer finished; waiting for the link to come online
				: Math.max(0, phases.findIndex((p) => p.id === phase))
	);

	/** SSH host key type -> the matching ssh-keygen command (G16). */
	const KEY_FILES: Record<string, [string, string]> = {
		ed25519: ['ED25519', '/etc/ssh/ssh_host_ed25519_key.pub'],
		ecdsa: ['ECDSA', '/etc/ssh/ssh_host_ecdsa_key.pub'],
		rsa: ['RSA', '/etc/ssh/ssh_host_rsa_key.pub']
	};
	const keyType = $derived.by(() => {
		const t = (nx?.host_key_type ?? '').toLowerCase();
		const k = t.includes('ed25519') ? 'ed25519' : t.includes('ecdsa') ? 'ecdsa' : t.includes('rsa') ? 'rsa' : '';
		return k ? KEY_FILES[k] : undefined;
	});
	const keygen = $derived(
		keyType ? `ssh-keygen -lf ${keyType[1]}` : 'for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$f"; done'
	);

	// Completion + failure are driven by the node record (kept fresh by node_status events).
	// Once the agent is online with a public key, the user must verify its fingerprint.
	$effect(() => {
		if (stage !== 'install' || !node || finished) return;
		if (node.status === 'online' && node.pubkey) {
			finished = true;
			void app.refreshAfterChange().then(() => {
				const n = app.nodes.find((x) => x.id === node.id) ?? node;
				// a repaired server that still has the key the user verified needs no new check
				if (pins.stateOf(n) === 'pinned') afterVerify(n);
				else stage = 'verify';
			});
		}
	});

	// Resume: the server this browser was connecting, else the newest online unverified one.
	let resumed = false;
	$effect(() => {
		if (!resume || resumed || stage !== 'form' || !app.dataLoaded) return;
		const saved = remembered();
		const mine = saved ? app.nodes.find((n) => n.id === saved && pins.stateOf(n) !== 'pinned') : undefined;
		const n =
			mine ??
			[...app.unverifiedNodes].filter((x) => !!x.pubkey).sort((a, b) => ms(b.created_at) - ms(a.created_at))[0];
		if (!n) return; // keep watching: a server may come online while this form is open
		resumed = true;
		nodeId = n.id;
		name = n.name;
		if (n.status === 'online' && n.pubkey) {
			finished = true;
			stage = 'verify';
		} else if (n.status === 'pending_host_confirm') stage = 'confirm';
		else stage = 'install';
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

	// Opening on an existing server (Retry / Repair from a card or the detail page).
	let seeded = false;
	$effect(() => {
		if (!target || seeded) return;
		seeded = true;
		name = target.node.name;
		host = target.node.host;
		port = String(target.node.port || 22);
		const o = target.node.install_opts;
		if (o) opts = { with_docker: !!o.with_docker, with_browser: !!o.with_browser, no_swap: !!o.no_swap };
	});

	function wipeCreds() {
		password = '';
		privateKey = '';
		passphrase = '';
		sudoPassword = '';
	}
	const chosenOpts = (): InstallOpts | undefined => {
		const o = Object.fromEntries(Object.entries(opts).filter(([, v]) => v)) as InstallOpts;
		return Object.keys(o).length ? o : undefined;
	};
	function auth(): NodeAuth {
		const sudo = !isRoot && sudoPassword ? { sudo_password: sudoPassword } : {};
		return authType === 'password'
			? { type: 'password', password, ...sudo }
			: { type: 'key', private_key: privateKey, ...(passphrase ? { passphrase } : {}), ...sudo };
	}
	function credsMissing(): string {
		if (!username.trim()) return 'Enter the username.';
		if (authType === 'password' ? !password : !privateKey.trim())
			return authType === 'password' ? 'Enter the SSH password.' : 'Paste your private key.';
		return '';
	}

	async function submitSsh(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!host.trim()) return void (error = 'Enter the host and username.');
		const missing = credsMissing();
		if (missing) return void (error = missing);
		busy = true;
		try {
			const io = chosenOpts();
			const n = await api.createNode({
				name: name.trim() || host.trim(),
				host: host.trim(),
				port: Number(port) || 22,
				username: username.trim(),
				auth: auth(),
				...(io ? { install_opts: io } : {})
			});
			app.upsertNode(n);
			nodeId = n.id;
			remember(n.id);
			stage = 'confirm';
		} catch (err) {
			error = errMessage(err);
		} finally {
			wipeCreds();
			busy = false;
		}
	}

	/** Retry / repair the install on an existing server. */
	async function submitRedo(e: SubmitEvent) {
		e.preventDefault();
		if (!redo) return;
		error = '';
		const missing = sshTarget ? credsMissing() : '';
		if (missing) return void (error = missing);
		busy = true;
		try {
			const io = chosenOpts();
			const body = {
				...(sshTarget ? { username: username.trim(), auth: auth() } : {}),
				...(io ? { install_opts: io } : {})
			};
			const r = redo.kind === 'repair' ? await api.repair(redo.node.id, body) : await api.retryInstall(redo.node.id, body);
			live.resetProgress(redo.node.id);
			app.upsertNode(r.node);
			nodeId = r.node.id;
			remember(r.node.id);
			command = r.command ?? '';
			finished = false;
			again = null;
			stage = r.node.status === 'pending_host_confirm' ? 'confirm' : 'install';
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
			const r = await api.joinToken(name.trim(), chosenOpts());
			app.upsertNode(r.node);
			nodeId = r.node.id;
			remember(r.node.id);
			command = r.command;
			stage = 'install';
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}

	async function copy(text: string, what: string) {
		try {
			await navigator.clipboard.writeText(text);
			toast.ok(`${what} copied.`);
		} catch {
			toast.err('Could not copy. Select the text and copy it manually.');
		}
	}

	/** Back to the form to run the install again on the same server. */
	function retryHere() {
		if (!node) return;
		again = { node, kind: 'retry' };
		error = '';
		if (!node.host) tab = 'command';
		stage = 'form';
	}

	// After the key is verified: offer to put a model key on the server, then finish.
	const missingKeys = $derived(node ? app.secrets.filter((s) => s.kind === 'model' && !s.nodes.includes(node.id)) : []);
	function afterVerify(n: SynusNode) {
		if (keyStep) stage = 'key';
		else finish(n);
	}
	function finish(n: SynusNode) {
		remember(null);
		oncomplete?.(n);
	}

	async function cancel() {
		// Retrying an existing server never deletes it; a new one is removed again.
		if (nodeId && !target) {
			await api.deleteNode(nodeId).catch(() => {});
			pins.unpin(nodeId);
		}
		remember(null);
		await app.refreshNodes().catch(() => {});
		nodeId = null;
		command = '';
		verified = false;
		finished = false;
		again = null;
		stage = 'form';
		oncancel?.();
	}
</script>

{#snippet options()}
	<details class="rounded-lg border border-border px-3.5 py-2.5" data-testid="install-options">
		<summary class="cursor-pointer text-label font-normal">Install options</summary>
		<div class="mt-2.5 space-y-2 pb-1">
			<p class="text-sm text-subtle" data-testid="system-changes-note">System changes, such as installing packages, nginx or the firewall, are done by the agent later, and each one asks for your approval in chat.</p>
			<label class="flex cursor-pointer items-start gap-2.5 text-sm">
				<input type="checkbox" class="mt-[3px] h-4 w-4 accent-[var(--accent)]" bind:checked={opts.with_docker} />
				<span>Install Docker</span>
			</label>
			<label class="flex cursor-pointer items-start gap-2.5 text-sm">
				<input type="checkbox" class="mt-[3px] h-4 w-4 accent-[var(--accent)]" bind:checked={opts.with_browser} />
				<span>Install browser libraries <span class="text-subtle">(so the agent can use a web browser)</span></span>
			</label>
			<label class="flex cursor-pointer items-start gap-2.5 text-sm">
				<input type="checkbox" class="mt-[3px] h-4 w-4 accent-[var(--accent)]" bind:checked={opts.no_swap} />
				<span>Don’t add a swapfile <span class="text-subtle">(Synus adds 2 GB of swap when the server has less than 2 GB of memory)</span></span>
			</label>
		</div>
	</details>
{/snippet}

{#snippet credentials()}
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
	{#if !isRoot}
		<Input
			label="Sudo password (if sudo asks for one)"
			type="password"
			bind:value={sudoPassword}
			autocomplete="new-password"
			hint={authType === 'password' ? 'Leave empty if it’s the same as the SSH password.' : 'Leave empty if sudo doesn’t ask for a password.'}
		/>
	{/if}
{/snippet}

{#if stage === 'form' && redo}
	<form class="space-y-4" onsubmit={submitRedo} autocomplete="off" aria-label={redo.kind === 'repair' ? 'Repair server' : 'Retry install'}>
		<p class="text-base">
			{#if redo.kind === 'repair'}
				Install Synus again on <span class="font-medium">{redo.node.name}</span>. It keeps its registration, key and files.
			{:else}
				Run the install on <span class="font-medium">{redo.node.name}</span> again.
			{/if}
		</p>
		{#if sshTarget}
			<p class="font-mono text-sm text-muted" style="letter-spacing:0">{redo.node.host}:{redo.node.port}</p>
			{@render credentials()}
			<p class="flex items-start gap-2 text-sm text-muted">
				<Icon name="shield" size={14} class="mt-[3px] text-subtle" />
				<span>Synus never stores SSH logins, so enter them again. Used once and held in memory only.</span>
			</p>
		{:else}
			<p class="text-sm text-muted">You’ll get a new one-line command to run on the server.</p>
		{/if}
		{@render options()}
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		<div class="flex gap-2 pt-1">
			<Button type="submit" variant="primary" loading={busy}>
				{sshTarget ? (redo.kind === 'repair' ? 'Repair' : 'Retry install') : 'Get a new install command'}
			</Button>
			{#if oncancel || again}<Button variant="ghost" onclick={() => (again ? ((again = null), (stage = 'install')) : oncancel?.())}>Cancel</Button>{/if}
		</div>
	</form>
{:else if stage === 'form'}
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
			{@render credentials()}
			{@render options()}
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
			{@render options()}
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
			<p class="eyebrow mb-1.5">{keyType ? `${keyType[0]} key · SHA256 fingerprint` : 'SHA256 fingerprint'}</p>
			<p class="break-all font-mono text-sm" style="letter-spacing:0">{node.host_fingerprint}</p>
		</div>
		<p class="text-sm text-muted">
			On the server, run
			<code class="rounded-sm border border-border bg-surface px-1.5 py-0.5 font-mono text-xs" style="letter-spacing:0" data-testid="keygen-command">{keygen}</code>
			{keyType ? '' : 'and compare the line that matches'} or look it up in your provider’s console.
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
		<VerifyServer {node} changed={pins.stateOf(node) === 'mismatch'} onpinned={() => afterVerify(node)} />
		{#if !target}<Button variant="ghost" size="sm" onclick={cancel}>Remove this server</Button>{/if}
	</div>
{:else if stage === 'key' && node}
	<section class="space-y-4" aria-label="Model key for this server">
		<p class="flex items-center gap-2 text-label text-done"><Icon name="check" size={15} /> {node.name} is verified</p>
		<div class="rounded-lg border border-border-strong bg-surface p-4">
			<p class="flex items-center gap-2 text-label"><Icon name="key" size={15} class="text-muted" /> Give it a model key</p>
			{#if app.hasCloudKey}
				<p class="mt-1.5 text-sm text-muted" data-testid="hub-keys-work">
					Keys you stored on Synus already work on this server. Synus passes the requests through, and the keys never leave Synus.
				</p>
			{:else}
				<p class="mt-1.5 text-sm text-muted">The agent needs a model key to work. Add one stored on Synus, or one locked to this server.</p>
			{/if}
			{#if missingKeys.length}
				<ul class="mt-3 space-y-1.5">
					{#each missingKeys as s (s.id)}
						<li class="flex items-center justify-between gap-3">
							<span class="min-w-0 truncate text-sm text-muted">{s.label}</span>
							<Button variant="secondary" size="sm" onclick={() => (addKey = s)}>Lock to this server</Button>
						</li>
					{/each}
				</ul>
			{/if}
			<div class="mt-3"><Button variant="ghost" size="sm" href="/settings/models">Add a model key</Button></div>
		</div>
		<div class="flex gap-2">
			<Button variant="primary" onclick={() => finish(node)}>Done</Button>
		</div>
	</section>
	<SecretValueModal secret={addKey} targets={[node]} mode="add" onclose={() => (addKey = null)} />
{:else if stage === 'install'}
	<div class="space-y-5">
		{#if command}
			<div>
				<p class="text-base">Run this on your server as root or as a user with sudo. It expires in 30 minutes and works once.</p>
				<div class="mt-3 flex items-start gap-2 rounded-lg border border-border-strong bg-surface p-3">
					<code class="min-w-0 flex-1 break-all font-mono text-[12.5px] leading-relaxed" style="letter-spacing:0">{shownCommand}</code>
					<Button variant="secondary" size="sm" icon label="Copy command" onclick={() => copy(shownCommand, 'Command')}><Icon name="copy" size={14} /></Button>
				</div>
			</div>
		{/if}

		{#if failure}
			<div class="rounded-lg border border-border-strong p-4" role="alert" aria-label="Install failed">
				<p class="flex items-center gap-2 text-label"><Dot state="error" /> The install didn’t finish</p>
				<p class="mt-1.5 text-sm" data-testid="install-error">{failure.text}</p>
				{#if failure.code}<p class="mt-0.5 font-mono text-xs text-subtle" style="letter-spacing:0">{failure.code}</p>{/if}
				{#if logTail}
					<pre class="mt-3 max-h-48 overflow-auto rounded-md border border-border bg-surface px-3 py-2.5 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0" data-testid="install-log">{logTail.split('\n').slice(-40).join('\n')}</pre>
				{/if}
				<div class="mt-3 flex flex-wrap gap-2">
					<Button variant="primary" size="sm" onclick={retryHere}><Icon name="retry" size={14} /> Retry</Button>
					{#if logTail}<Button variant="ghost" size="sm" onclick={() => copy(logTail, 'Log')}>Copy log</Button>{/if}
					{#if !target}<Button variant="ghost" size="sm" onclick={cancel}>Remove this server</Button>{/if}
				</div>
			</div>
		{:else}
			<ol class="space-y-2.5" aria-label="Install progress">
				{#each phases as p, i (p.id)}
					<li class="flex items-center gap-3 text-base {i > phaseIdx ? 'text-subtle' : i === phaseIdx ? 'text-fg' : 'text-muted'}" data-state={i < phaseIdx ? 'done' : i === phaseIdx ? 'active' : 'todo'}>
						<span class="flex w-4 justify-center">
							{#if i < phaseIdx}<Icon name="check" size={15} class="text-done" />
							{:else if i === phaseIdx}<Dot state="running" />
							{:else}<Dot state="idle" size={6} pulse={false} />{/if}
						</span>
						{p.label}
					</li>
				{/each}
			</ol>
			{#if command && !phase}
				<p class="text-sm text-muted">Waiting for your server to check in…</p>
			{/if}
			{#if progress?.log.length}
				<pre class="max-h-40 overflow-auto rounded-lg border border-border bg-surface px-3.5 py-3 font-mono text-[12px] leading-relaxed text-muted" style="letter-spacing:0">{progress.log.slice(-8).join('\n')}</pre>
			{/if}
			{#if node?.status === 'online'}
				<p class="flex items-center gap-2 text-label text-done"><Icon name="check" size={15} /> {node.name} is online</p>
			{/if}
			<Button variant="ghost" size="sm" onclick={cancel}>{target ? 'Close' : 'Cancel'}</Button>
		{/if}
	</div>
{/if}
