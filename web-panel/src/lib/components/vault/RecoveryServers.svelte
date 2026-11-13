<script lang="ts">
	// Optional recovery servers: your vault key sealed to your own server (max 2), so that if you lose
	// every other way in you can still get back after a 24 hour wait, enforced by that server.
	import { onMount } from 'svelte';
	import { errMessage } from '$lib/api/client';
	import { pvault, type PvKeywrap } from '$lib/api/pvault';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { vault } from '$lib/vault/vault.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';

	interface Props {
		onchange?: () => void;
	}
	let { onchange }: Props = $props();

	let wraps = $state<PvKeywrap[]>([]);
	let picked = $state<string[]>([]);
	let pin = $state('');
	let pin2 = $state('');
	let busy = $state(false);
	let error = $state('');

	const existing = $derived(wraps.filter((w) => w.kind === 'node'));
	const candidates = $derived(vault.nodeInfo.filter((n) => n.state === 'pinned' && !existing.some((w) => w.params.node_id === n.nodeId)));
	const room = $derived(Math.max(0, 2 - existing.length));
	const nameOf = (id: string) => app.nodes.find((n) => n.id === id)?.name ?? 'a server';
	const pinOk = $derived(/^\d{10,}$/.test(pin));

	async function load() {
		try {
			wraps = await pvault.keywraps();
		} catch {
			/* vault closed */
		}
		await vault.loadNodeInfo();
	}
	onMount(() => void load());

	function toggle(id: string) {
		picked = picked.includes(id) ? picked.filter((x) => x !== id) : picked.length < room ? [...picked, id] : picked;
	}
	async function add() {
		error = '';
		if (!picked.length) return void (error = 'Pick a server.');
		if (!pinOk) return void (error = 'The recovery PIN needs at least 10 digits.');
		if (pin !== pin2) return void (error = 'The two PINs do not match.');
		busy = true;
		try {
			for (const id of picked) {
				await vault.addRecoveryServer(id);
				const delivered = await vault.sendRecoveryPin(id, pin);
				if (!delivered) toast.warn('The recovery server was added, but this Synus hub cannot deliver the PIN to it yet. Recovery through it will not work until it can.');
			}
			toast.ok('Recovery server added.');
			pin = pin2 = '';
			picked = [];
			await load();
			onchange?.();
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = false;
		}
	}
	async function remove(w: PvKeywrap) {
		try {
			await pvault.deleteKeywrap(w.id);
			await load();
			onchange?.();
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
</script>

<div class="space-y-4" data-testid="recovery-servers">
	<p class="max-w-xl text-sm text-muted">
		If you lose your passphrase, recovery code, passkeys and every trusted browser, a recovery server can give you back access. A request needs your login, an email or authenticator code, a recovery PIN, and then a <strong class="font-medium text-fg">24 hour wait on that server</strong>, with a cancel link emailed to you. The trade-off: this lets your own server help recover your vault, so only pick servers you fully control. Skip this if you would rather accept that lost keys mean lost data.
	</p>

	{#if existing.length}
		<ul class="divide-y divide-border border-y border-border">
			{#each existing as w (w.id)}
				<li class="flex items-center gap-3 py-3">
					<span class="flex-1 truncate text-label">{nameOf(String(w.params.node_id))}</span>
					<Badge tone="ok">Recovery server</Badge>
					<Button variant="ghost" size="sm" onclick={() => remove(w)} label="Remove recovery server {nameOf(String(w.params.node_id))}">Remove</Button>
				</li>
			{/each}
		</ul>
	{/if}

	{#if room > 0}
		{#if candidates.length}
			<fieldset class="space-y-1.5">
				<legend class="label mb-1.5">Servers (up to {room} more)</legend>
				{#each candidates as n (n.nodeId)}
					<label class="pressable flex cursor-pointer items-center gap-3 rounded-md border border-border px-3 py-2 hover:border-border-strong">
						<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={picked.includes(n.nodeId)} onchange={() => toggle(n.nodeId)} />
						<span class="flex-1 truncate text-label font-normal">{nameOf(n.nodeId)}</span>
					</label>
				{/each}
			</fieldset>
			<div class="grid gap-4 sm:grid-cols-2">
				<Input label="Recovery PIN (10+ digits)" type="password" bind:value={pin} autocomplete="off" hint="Stored only on that server. Not your passphrase." />
				<Input label="Repeat PIN" type="password" bind:value={pin2} autocomplete="off" />
			</div>
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<Button loading={busy} onclick={add}>Add recovery server</Button>
		{:else}
			<p class="rounded-md border border-dashed border-border px-4 py-4 text-sm text-muted">No verified servers yet. Verify a server under Vault, Servers first.</p>
		{/if}
	{:else}
		<p class="text-sm text-subtle">You have two recovery servers, the maximum.</p>
	{/if}
</div>
