<script lang="ts">
	// Servers and their vault keys. A server can only receive vault items after the user compared the
	// fingerprint shown here (computed in this browser from the key the hub reported) with the one
	// printed on the server itself, then pinned it. A changed key blocks sharing until re-verified.
	import { onMount } from 'svelte';
	import { errMessage } from '$lib/api/client';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { normFp, vaultFingerprint } from '$lib/vault/crypto';
	import { b64e } from '$lib/vault/encoding';
	import { getRing } from '$lib/vault/session';
	import type { NodeVaultInfo } from '$lib/vault/share';
	import { vault } from '$lib/vault/vault.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';

	let verifying = $state<NodeVaultInfo | null>(null);
	let typed = $state('');
	let busy = $state(false);
	let trusting = $state<string | null>(null);
	async function trust(nodeId: string) {
		trusting = nodeId;
		try {
			await vault.trustServer(nodeId);
			toast.ok('Done. This server will now accept items from your vault.');
		} catch (e) {
			toast.err(errMessage(e));
		} finally {
			trusting = null;
		}
	}

	// The vault signing key's fingerprint: the first time a server sees your vault it holds off until its owner
	// confirms this value with `synus-vaultd trust-confirm`, so a hub cannot slip in its own key.
	let signFp = $state('');
	onMount(() => {
		void vault.loadNodeInfo();
		vaultFingerprint(b64e(getRing().keys.signPub)).then((f) => (signFp = f)).catch(() => {});
	});

	const rows = $derived(
		app.nodes.map((n) => ({ node: n, info: vault.nodeInfo.find((k) => k.nodeId === n.id) ?? null }))
	);
	const match = $derived(!!verifying && normFp(typed) === normFp(verifying.fp));

	async function pin() {
		if (!verifying || !match) return;
		busy = true;
		try {
			await vault.pinServer(verifying.nodeId, verifying.reportedPub);
			toast.ok('Server verified. Items can now be shared with it.');
			verifying = null;
			typed = '';
		} catch (e) {
			toast.err(errMessage(e));
		} finally {
			busy = false;
		}
	}
</script>

<section aria-labelledby="vault-servers-h">
	<h3 id="vault-servers-h" class="text-label">Servers</h3>
	<p class="mb-4 mt-1 max-w-xl text-sm text-muted">
		Your servers hold the logins and keys you share with them, so your agent can use them without ever showing them to you or to a chat. Verify each server once so Synus can never swap in a fake one.
	</p>
	{#if signFp}
		<p class="mb-4 max-w-xl text-sm text-muted" data-testid="vault-sign-fp">
			Your vault's signing fingerprint is <span class="font-mono" style="letter-spacing:0">{signFp}</span>. Servers installed from the command shown in this app already expect it. For a server installed without it, use "Trust this server's vault" below once you know the server is yours.
		</p>
	{/if}
	{#if rows.length}
		<ul class="divide-y divide-border border-y border-border" data-testid="vault-servers">
			{#each rows as r (r.node.id)}
				<li class="flex items-center gap-3 py-3.5">
					<div class="min-w-0 flex-1">
						<p class="truncate text-label">{r.node.name}</p>
						<p class="truncate text-sm text-subtle">
							{#if !r.info}Waiting for this server's vault to report its key{:else if r.info.state === 'pinned'}Vault key verified{:else if r.info.state === 'mismatch'}Vault key changed. Sharing is paused{:else}Vault key not verified{/if}
						</p>
					</div>
					{#if r.info?.state === 'pinned'}
						<Badge tone="ok">Verified</Badge>
						<Button variant="ghost" size="sm" loading={trusting === r.info.nodeId} onclick={() => r.info && trust(r.info.nodeId)} label="Trust {r.node.name}'s vault">Trust this server's vault</Button>
						<Button variant="ghost" size="sm" onclick={() => r.info && vault.unpinServer(r.info.nodeId)} label="Stop trusting {r.node.name}">Remove</Button>
					{:else if r.info}
						<Button size="sm" onclick={() => { verifying = r.info; typed = ''; }}>{r.info.state === 'mismatch' ? 'Re-verify' : 'Verify'}</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">Connect a server to share logins and keys with it.</p>
	{/if}
</section>

<Modal open={!!verifying} title="Verify server" description="Compare this fingerprint with the one your server prints." width="max-w-md" onclose={() => (verifying = null)}>
	{#if verifying}
		<div class="space-y-4">
			<p class="rounded-md border border-border-strong px-3 py-3 text-center font-mono text-base" style="letter-spacing:0.04em" data-testid="vault-fp">{verifying.fp}</p>
			<p class="text-sm text-muted">On the server run <span class="font-mono" style="letter-spacing:0">sudo synus-vaultd fingerprint</span> and type what it prints.</p>
			<Input label="Fingerprint from the server" bind:value={typed} mono placeholder="XXXX-XXXX-…" error={typed && !match ? "That doesn't match. Do not continue if it still differs." : undefined} />
		</div>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (verifying = null)}>Cancel</Button>
		<Button variant="primary" disabled={!match} loading={busy} onclick={pin}>It matches</Button>
	{/snippet}
</Modal>
