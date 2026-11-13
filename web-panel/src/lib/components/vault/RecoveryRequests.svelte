<script lang="ts">
	// Shows a running "recover my vault through a server" request with a way to cancel it. Renders nothing otherwise.
	import { onMount } from 'svelte';
	import { errMessage } from '$lib/api/client';
	import { pvault, type PvRecoveryStatus } from '$lib/api/pvault';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '../Button.svelte';

	let rec = $state<PvRecoveryStatus | null>(null);
	let busy = $state(false);
	let error = $state('');

	const active = $derived(!!rec?.recovery_id && (rec.status === 'pending' || rec.status === 'ready'));
	const readyAt = $derived(rec?.ready_at ? new Date(rec.ready_at * 1000).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '');

	async function load() {
		try {
			rec = await pvault.recoveryStatus();
		} catch {
			rec = null;
		}
	}
	onMount(() => void load());

	async function cancel() {
		if (!rec?.recovery_id) return;
		busy = true;
		error = '';
		try {
			await pvault.recoveryCancel(rec.recovery_id);
			toast.ok('Recovery request cancelled.');
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = false;
			await load();
		}
	}
</script>

{#if active}
	<section class="mt-12" aria-labelledby="rec-req-h" data-testid="recovery-request">
		<h3 id="rec-req-h" class="mb-1 text-label">Recovery request</h3>
		<div class="flex flex-wrap items-center gap-3 rounded-md border border-border-strong px-4 py-3">
			<p class="min-w-0 flex-1 text-sm">
				{rec?.status === 'ready' ? 'Server recovery is ready to use.' : 'Server recovery requested.'}
				{#if readyAt}<span class="text-muted"> {rec?.status === 'ready' ? 'Ready since' : 'Ready at'} {readyAt}.</span>{/if}
				<span class="block text-subtle">If this wasn't you, cancel it now and change your password.</span>
			</p>
			<Button size="sm" loading={busy} onclick={cancel}>Cancel request</Button>
		</div>
		{#if error}<p class="mt-2 text-sm text-danger" role="alert">{error}</p>{/if}
	</section>
{/if}
