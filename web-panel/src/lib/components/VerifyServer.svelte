<script lang="ts">
	// "Verify this server": the user compares the key fingerprint shown here (computed in
	// this browser from the public key the hub reported) with the one printed on their own
	// server. Only after they confirm is {node_id: pubkey} pinned; Synus seals secrets only
	// to pinned keys, so a hub that swaps a node's key can never receive a usable secret.
	import type { SynusNode } from '$lib/api/types';
	import { normFingerprint, pubkeyFingerprint } from '$lib/crypto/seal';
	import { pins } from '$lib/state/pins.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Icon from './Icon.svelte';
	import Input from './Input.svelte';

	interface Props {
		node: SynusNode;
		/** the node already has a pinned key and the hub now reports another one */
		changed?: boolean;
		onpinned?: () => void;
	}
	let { node, changed = false, onpinned }: Props = $props();

	// Fingerprint of exactly the key we would pin, computed locally.
	let shown = $state<{ key: string; fp: string } | null>(null);
	let invalid = $state(false);
	let typed = $state('');
	let confirmed = $state(false);

	// A derived string only changes when the key itself changes (node objects are replaced on every refresh).
	const pubkey = $derived(node.pubkey);
	$effect(() => {
		const key = pubkey;
		confirmed = false;
		shown = null;
		invalid = false;
		if (!key) return;
		let alive = true;
		pubkeyFingerprint(key).then(
			(fp) => alive && (shown = { key, fp }),
			() => alive && (invalid = true)
		);
		return () => (alive = false);
	});

	const fp = $derived(shown?.fp ?? '');
	// The hub also reports a fingerprint. If it disagrees with the key it reported, something is wrong.
	const hubDisagrees = $derived(
		!!shown && !!node.pubkey_fingerprint && normFingerprint(node.pubkey_fingerprint) !== normFingerprint(shown.fp)
	);
	const typedState = $derived(
		!typed.trim() || !shown ? 'empty' : normFingerprint(typed) === normFingerprint(shown.fp) ? 'match' : 'differ'
	);
	const canPin = $derived(!!shown && confirmed && !hubDisagrees && typedState !== 'differ');

	function pin() {
		if (!shown || !canPin || shown.key !== node.pubkey) return;
		pins.pin(node.id, shown.key);
		toast.ok(`${node.name} verified.`);
		onpinned?.();
	}
</script>

<section
	class="rounded-lg border p-4 {changed ? 'border-danger' : 'border-border-strong bg-surface'}"
	aria-label={changed ? 'Server key changed' : 'Verify this server'}
>
	{#if changed}
		<p class="flex items-center gap-2 text-label text-danger" role="alert">
			<Icon name="alert" size={15} /> This server’s key changed
		</p>
		<p class="mt-1.5 text-sm text-muted">
			Synus is not sending anything to {node.name}. The key reported now is different from the one you verified.
			This is expected if you reinstalled the agent. If you didn’t, treat the server or this connection as compromised.
		</p>
	{:else}
		<p class="flex items-center gap-2 text-label"><Icon name="shield" size={15} class="text-muted" /> Verify this server</p>
		<p class="mt-1.5 text-sm text-muted">
			Your keys are locked to {node.name}’s key. Check that the fingerprint below matches your server, so Synus can’t swap in a different one.
		</p>
	{/if}

	<div class="mt-3 rounded-md border border-border bg-bg p-3">
		<p class="eyebrow mb-1">{changed ? 'New key fingerprint' : 'Key fingerprint'}</p>
		{#if invalid}
			<p class="text-sm text-danger">This server reported an invalid key.</p>
		{:else}
			<p class="break-all font-mono text-sm" style="letter-spacing:0" data-testid="node-fingerprint">{fp || '…'}</p>
		{/if}
	</div>

	<p class="mt-3 text-sm text-muted">
		On the server, run
		<code class="rounded-sm border border-border bg-bg px-1.5 py-0.5 font-mono text-xs" style="letter-spacing:0">sudo synus-link pubkey --fingerprint</code>.
		If you used the one-command install, it’s also printed at the end of the install output.
	</p>

	{#if hubDisagrees}
		<p class="mt-3 text-sm text-danger" role="alert">
			The fingerprint Synus reports for this server doesn’t match its key. Don’t trust this server. Remove it and start over.
		</p>
	{/if}

	<div class="mt-3">
		<Input
			label="Paste the fingerprint from your server (optional)"
			bind:value={typed}
			mono
			placeholder="ABCD EFGH …"
			autocomplete="off"
			error={typedState === 'differ' ? 'That doesn’t match. Check the server output.' : undefined}
		/>
		{#if typedState === 'match'}
			<p class="mt-1.5 flex items-center gap-1.5 text-sm text-done"><Icon name="check" size={14} /> Matches</p>
		{/if}
	</div>

	<label class="mt-3 flex cursor-pointer items-center gap-2.5 text-label font-normal">
		<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={confirmed} disabled={!shown || hubDisagrees} />
		It matches. Trust this server’s key.
	</label>

	<div class="mt-3">
		<Button variant="primary" size="sm" disabled={!canPin} onclick={pin}>{changed ? 'Trust the new key' : 'Verify server'}</Button>
	</div>
</section>
