<script lang="ts">
	// An approval the agent is waiting on (command, connector side effect, or a privileged root-helper
	// action), or a clarify question it wants answered. The hub decides which choices exist.
	import { tick } from 'svelte';
	import { api } from '$lib/api';
	import type { ApprovalChoice } from '$lib/api/types';
	import { live, type ApprovalRow } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { app } from '$lib/state/app.svelte';
	import { fleet } from '$lib/state/fleet.svelte';
	import { approvalRows, connectorToolInfo } from '$lib/util/steps';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';
	import LoginRequestCard from './vault/LoginRequestCard.svelte';
	import { isVaultLoginRequest } from '$lib/vault/login-request';

	interface Props {
		taskId: string;
		approval: ApprovalRow;
		compact?: boolean;
	}
	let { taskId, approval, compact = false }: Props = $props();
	let busy = $state<ApprovalChoice | 'answer' | null>(null);
	let card = $state<HTMLDivElement | null>(null);
	let reply = $state('');

	const pending = $derived(approval.status === 'pending');
	// an approval from a task that another task handed to a server says who asks: "vps-3 asks"
	const asker = $derived.by(() => {
		const t = live.tasks[taskId];
		if (!t?.parent_task_id) return '';
		return app.nodes.find((n) => n.id === t.node_id)?.name || fleet.labelOf(taskId);
	});
	const clarify = $derived(approval.kind === 'clarify');
	const loginForm = $derived(isVaultLoginRequest(approval));
	const privileged = $derived(approval.kind === 'privileged');
	// side-effect connector tools (gmail_send ...) show exactly what will be done
	const info = $derived(connectorToolInfo(approval.tool));
	const rows = $derived(approval.tool ? approvalRows(approval.tool, approval.args ?? null) : []);

	// a root-helper action only ever offers once or deny; everything else shows what the hub allows (default once/deny)
	const ORDER: ApprovalChoice[] = ['once', 'session', 'always', 'deny'];
	const choices = $derived.by(() => {
		if (privileged) return ['once', 'deny'] as ApprovalChoice[];
		const given = approval.choices?.length ? approval.choices : (['once', 'deny'] as ApprovalChoice[]);
		const list = ORDER.filter((c) => given.includes(c));
		return list.includes('deny') ? list : [...list, 'deny' as ApprovalChoice];
	});
	const LABEL: Record<ApprovalChoice, string> = {
		once: 'Approve',
		session: 'Allow for this session',
		always: 'Always allow',
		deny: 'Deny'
	};
	const DONE: Record<string, string> = { session: 'Approved for this session', always: 'Always allowed' };

	const priv = $derived(approval.privileged);
	const exact = $derived(approval.command ?? (priv ? [priv.verb, ...(priv.args ?? [])].join(' ') : ''));
	const privRows = $derived(
		priv
			? [
					{ label: 'Action', value: priv.verb },
					...(priv.args?.length ? [{ label: 'Arguments', value: priv.args.join(' ') }] : []),
					...(priv.path ? [{ label: 'Path', value: priv.path }] : []),
					...(priv.size !== undefined ? [{ label: 'Size', value: `${priv.size} bytes` }] : []),
					...(priv.sha256 ? [{ label: 'SHA-256', value: priv.sha256 }] : [])
				]
			: []
	);

	const statusText = $derived(
		approval.status === 'approved'
			? (DONE[approval.answer ?? ''] ?? 'Approved')
			: approval.status === 'denied'
				? 'Denied'
				: clarify && approval.answer !== undefined
					? 'Answered'
					: 'Resolved'
	);

	async function settle(run: () => Promise<void>) {
		try {
			await run();
			// the buttons are gone now: keep keyboard focus inside the conversation
			await tick();
			card?.focus();
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}

	function decide(choice: ApprovalChoice) {
		busy = choice;
		return settle(async () => {
			await api.respond(taskId, {
				approval_id: approval.approval_id,
				decision: choice === 'deny' ? 'deny' : 'approve',
				choice
			});
			live.markApproval(taskId, approval.approval_id, choice === 'deny' ? 'denied' : 'approved', { answer: choice });
		});
	}

	function answer(text: string) {
		const t = text.trim();
		if (!t) return Promise.resolve();
		busy = 'answer';
		return settle(async () => {
			await api.respond(taskId, { approval_id: approval.approval_id, decision: 'answer', text: t });
			live.markApproval(taskId, approval.approval_id, 'closed', { answer: t });
		});
	}
</script>

<div
	bind:this={card}
	tabindex="-1"
	role={pending ? 'alert' : undefined}
	class="rise rounded-lg border border-border-strong bg-surface p-4 outline-none focus-visible:outline-2"
	data-testid={clarify ? 'clarify' : 'approval'}
	data-kind={approval.kind ?? 'approval'}
	data-tool={approval.tool ?? ''}
	data-child-task={asker ? taskId : undefined}
>
	<div class="flex items-center gap-2">
		<Dot state={pending ? 'waiting' : 'done'} />
		<span class="eyebrow">{pending ? (clarify ? 'A question for you' : privileged ? 'System change: needs your approval' : 'Needs your approval') : statusText}</span>
		{#if asker}<span class="rounded-full border border-border px-2 py-px text-xs text-muted" data-testid="approval-asker">{asker} asks</span>{/if}
		{#if approval.source === 'schedule'}<span class="rounded-full border border-border px-2 py-px text-xs text-subtle">From a scheduled job</span>{/if}
	</div>
	{#if info}
		<p class="mt-2 flex items-center gap-2 text-base {compact ? 'text-sm' : ''}" data-testid="approval-action">
			<Icon name={info.icon} size={16} class="text-muted" />
			<span class="font-medium">{info.action}</span>
			<span class="rounded-full border border-border px-2 py-px text-xs text-subtle">{info.connector}</span>
		</p>
	{/if}
	{#if clarify && loginForm}
		<p class="mt-2 whitespace-pre-wrap break-words border-l-2 border-border pl-3 text-sm italic text-muted {compact ? '' : 'sm:text-base'}" data-testid="approval-summary"><span class="not-italic text-subtle">The agent says: </span>{approval.summary}</p>
	{:else}
		<p class="whitespace-pre-wrap break-words {info ? 'mt-1 text-sm text-muted' : 'mt-2 text-base'} {compact ? 'text-sm' : ''}" data-testid="approval-summary">{approval.summary}</p>
	{/if}
	{#if rows.length}
		<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 rounded-md border border-border bg-bg px-3 py-2.5 text-sm" data-testid="approval-details">
			{#each rows as r (r.label)}
				<dt class="text-subtle">{r.label}</dt>
				<dd class="max-h-48 min-w-0 overflow-y-auto whitespace-pre-wrap break-words">{r.value}</dd>
			{/each}
		</dl>
	{/if}
	{#if privileged && privRows.length}
		<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 rounded-md border border-border bg-bg px-3 py-2.5 text-sm" data-testid="privileged-details">
			{#each privRows as r (r.label)}
				<dt class="text-subtle">{r.label}</dt>
				<dd class="min-w-0 whitespace-pre-wrap break-words font-mono text-[12.5px]" style="letter-spacing:0">{r.value}</dd>
			{/each}
		</dl>
		{#if priv?.detail}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<pre
				class="mt-2 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-md border border-border bg-bg px-3 py-2 font-mono text-[12.5px]"
				style="letter-spacing:0"
				tabindex="0"
				data-testid="privileged-content"
				aria-label="Full content to be written">{priv.detail}</pre>
		{/if}
	{/if}
	{#if exact && !clarify}
		<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
		<pre
			class="mt-3 max-h-72 overflow-y-auto whitespace-pre-wrap break-all rounded-md border border-border bg-bg px-3 py-2 font-mono text-[12.5px] text-muted"
			style="letter-spacing:0"
			tabindex="0"
			data-testid="approval-command"
			aria-label="Command">{exact}</pre>
	{/if}
	{#if clarify && loginForm}
		<LoginRequestCard {taskId} {approval} {compact} />
	{:else if clarify}
		{#if pending}
			{#if approval.options?.length}
				<div class="mt-3 flex flex-wrap gap-2" role="group" aria-label="Suggested answers">
					{#each approval.options as o (o)}
						<Button variant="secondary" size="sm" disabled={busy !== null} onclick={() => answer(o)}>{o}</Button>
					{/each}
				</div>
			{/if}
			<form
				class="mt-3 flex items-end gap-2"
				onsubmit={(e) => {
					e.preventDefault();
					void answer(reply);
				}}
			>
				<textarea
					bind:value={reply}
					rows="2"
					aria-label="Your answer"
					placeholder="Type your answer"
					data-testid="clarify-input"
					onkeydown={(e) => {
						if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
							e.preventDefault();
							void answer(reply);
						}
					}}
					class="min-h-[44px] w-full resize-none rounded-md border border-border bg-bg px-3 py-2 text-base text-fg placeholder:text-subtle focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
				></textarea>
				<Button variant="primary" size="sm" type="submit" label="Send answer" loading={busy === 'answer'} disabled={busy !== null || !reply.trim()}>Send</Button>
			</form>
		{:else if approval.answer}
			<p class="mt-3 rounded-md border border-border bg-bg px-3 py-2 text-sm text-muted" data-testid="clarify-answer">{approval.answer}</p>
		{/if}
	{:else if pending}
		<div class="mt-4 flex flex-wrap gap-2">
			{#each choices as c (c)}
				<Button
					variant={c === 'once' ? 'primary' : 'secondary'}
					size="sm"
					label="{LABEL[c]}: {approval.summary}"
					loading={busy === c}
					disabled={busy !== null}
					onclick={() => decide(c)}>{LABEL[c]}</Button
				>
			{/each}
		</div>
	{/if}
</div>
