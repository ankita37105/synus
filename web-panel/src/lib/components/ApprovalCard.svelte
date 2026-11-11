<script lang="ts">
	import { api } from '$lib/api';
	import { live, type ApprovalRow } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		taskId: string;
		approval: ApprovalRow;
		compact?: boolean;
	}
	let { taskId, approval, compact = false }: Props = $props();
	let busy = $state<'approve' | 'deny' | null>(null);

	async function decide(decision: 'approve' | 'deny') {
		busy = decision;
		try {
			await api.respond(taskId, { approval_id: approval.approval_id, decision });
			live.markApproval(taskId, approval.approval_id, decision === 'approve' ? 'approved' : 'denied');
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}
</script>

<div class="rise rounded-lg border border-border-strong bg-surface p-4">
	<div class="flex items-center gap-2">
		<Dot state={approval.status === 'pending' ? 'waiting' : 'done'} />
		<span class="eyebrow">{approval.status === 'pending' ? 'Needs your approval' : approval.status === 'approved' ? 'Approved' : approval.status === 'denied' ? 'Denied' : 'Resolved'}</span>
	</div>
	<p class="mt-2 text-base {compact ? 'text-sm' : ''}">{approval.summary}</p>
	{#if approval.command}
		<pre
			class="mt-3 overflow-x-auto rounded-md border border-border bg-bg px-3 py-2 font-mono text-[12.5px] text-muted"
			style="letter-spacing:0">{approval.command}</pre>
	{/if}
	{#if approval.status === 'pending'}
		<div class="mt-4 flex gap-2">
			<Button variant="primary" size="sm" loading={busy === 'approve'} disabled={busy !== null} onclick={() => decide('approve')}>Approve</Button>
			<Button variant="secondary" size="sm" loading={busy === 'deny'} disabled={busy !== null} onclick={() => decide('deny')}>Deny</Button>
		</div>
	{/if}
</div>
