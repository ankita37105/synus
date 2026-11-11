<script lang="ts">
	import { tick } from 'svelte';
	import { api } from '$lib/api';
	import { live, type ApprovalRow } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { approvalRows, connectorToolInfo } from '$lib/util/steps';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';

	interface Props {
		taskId: string;
		approval: ApprovalRow;
		compact?: boolean;
	}
	let { taskId, approval, compact = false }: Props = $props();
	let busy = $state<'approve' | 'deny' | null>(null);
	let card = $state<HTMLDivElement | null>(null);

	const pending = $derived(approval.status === 'pending');
	// side-effect connector tools (gmail_send ...) show exactly what will be done
	const info = $derived(connectorToolInfo(approval.tool));
	const rows = $derived(approval.tool ? approvalRows(approval.tool, approval.args ?? null) : []);

	async function decide(decision: 'approve' | 'deny') {
		busy = decision;
		try {
			await api.respond(taskId, { approval_id: approval.approval_id, decision });
			live.markApproval(taskId, approval.approval_id, decision === 'approve' ? 'approved' : 'denied');
			// the buttons are gone now: keep keyboard focus inside the conversation
			await tick();
			card?.focus();
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}
</script>

<div
	bind:this={card}
	tabindex="-1"
	role={pending ? 'alert' : undefined}
	class="rise rounded-lg border border-border-strong bg-surface p-4 outline-none focus-visible:outline-2"
	data-testid="approval"
	data-tool={approval.tool ?? ''}
>
	<div class="flex items-center gap-2">
		<Dot state={pending ? 'waiting' : 'done'} />
		<span class="eyebrow">{pending ? 'Needs your approval' : approval.status === 'approved' ? 'Approved' : approval.status === 'denied' ? 'Denied' : 'Resolved'}</span>
	</div>
	{#if info}
		<p class="mt-2 flex items-center gap-2 text-base {compact ? 'text-sm' : ''}" data-testid="approval-action">
			<Icon name={info.icon} size={16} class="text-muted" />
			<span class="font-medium">{info.action}</span>
			<span class="rounded-full border border-border px-2 py-px text-xs text-subtle">{info.connector}</span>
		</p>
	{/if}
	<p class="whitespace-pre-wrap break-words {info ? 'mt-1 text-sm text-muted' : 'mt-2 text-base'} {compact ? 'text-sm' : ''}">{approval.summary}</p>
	{#if rows.length}
		<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 rounded-md border border-border bg-bg px-3 py-2.5 text-sm" data-testid="approval-details">
			{#each rows as r (r.label)}
				<dt class="text-subtle">{r.label}</dt>
				<dd class="max-h-48 min-w-0 overflow-y-auto whitespace-pre-wrap break-words">{r.value}</dd>
			{/each}
		</dl>
	{/if}
	{#if approval.command}
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre
			class="mt-3 max-h-72 overflow-y-auto whitespace-pre-wrap break-all rounded-md border border-border bg-bg px-3 py-2 font-mono text-[12.5px] text-muted"
			style="letter-spacing:0"
			tabindex="0"
			aria-label="Command">{approval.command}</pre>
	{/if}
	{#if pending}
		<div class="mt-4 flex gap-2">
			<Button variant="primary" size="sm" label="Approve: {approval.summary}" loading={busy === 'approve'} disabled={busy !== null} onclick={() => decide('approve')}>Approve</Button>
			<Button variant="secondary" size="sm" label="Deny: {approval.summary}" loading={busy === 'deny'} disabled={busy !== null} onclick={() => decide('deny')}>Deny</Button>
		</div>
	{/if}
</div>
