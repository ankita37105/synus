<script module lang="ts">
	// What could happen if the user says yes, in a few plain words. Read from the command text,
	// the connector tool, or the root-helper action. Keep it short: it is a badge.
	export type Consequence = { label: string; tone: 'neutral' | 'warn' | 'err' };

	const DELETES = /(^|[\s;&|(])(rm|rmdir|shred|unlink|truncate|wipefs|del)\s|\bdrop\s+(table|database|schema)\b|\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+(-f|--force))|\bdelete\s+from\b|>\s*\/dev\/sd/i;
	const SYSTEM = /(^|[\s;&|(])(sudo|systemctl|service|chmod|chown|useradd|usermod|userdel|passwd|ufw|iptables|crontab|mount|umount|reboot|shutdown|kill|pkill|killall)\b/i;
	const INSTALLS = /\b(apt(-get)?|yum|dnf|apk|brew|pacman|snap)\s+(install|remove|purge|upgrade)\b|\b(pip3?|npm|pnpm|yarn|cargo|go|gem)\s+(install|add|i)\b|\bcurl\b[^|]*\|\s*(ba|z)?sh\b/i;
	const NETWORK = /\b(curl|wget|ssh|scp|rsync|nc|ftp|git\s+(push|clone|pull|fetch))\b|https?:\/\//i;
	const WRITES = /(^|[^>])>{1,2}\s*[^\s&]|\b(tee|mv|cp|sed\s+-i|touch|mkdir)\b/i;

	export function consequenceOf(command: string, opts: { privileged?: boolean; sideEffect?: boolean } = {}): Consequence | null {
		const c = command.trim();
		if (c && DELETES.test(c)) return { label: 'Deletes data', tone: 'err' };
		if (opts.privileged) return { label: 'Changes the system', tone: 'warn' };
		if (c && INSTALLS.test(c)) return { label: 'Installs software', tone: 'warn' };
		if (c && SYSTEM.test(c)) return { label: 'Changes the system', tone: 'warn' };
		if (opts.sideEffect) return { label: 'Acts for you', tone: 'warn' };
		if (c && NETWORK.test(c)) return { label: 'Uses the internet', tone: 'neutral' };
		if (c && WRITES.test(c)) return { label: 'Changes files', tone: 'neutral' };
		if (c) return { label: 'Runs a command', tone: 'neutral' };
		return null;
	}
</script>

<script lang="ts">
	// An approval the agent is waiting on (command, connector side effect, or a privileged root-helper
	// action), or a clarify question it wants answered. The hub decides which choices exist.
	// Layout: what it wants to do (one line) + a consequence badge, the exact command folded to two
	// lines, then Allow once / Always allow / Deny as ChoiceCard rows (A / B / C, letter keys work).
	// Once settled it shrinks to one quiet line. Behaviour, props and test ids are unchanged.
	import { tick } from 'svelte';
	import { api } from '$lib/api';
	import type { ApprovalChoice } from '$lib/api/types';
	import { live, type ApprovalRow } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { app } from '$lib/state/app.svelte';
	import { fleet } from '$lib/state/fleet.svelte';
	import { approvalRows, connectorToolInfo } from '$lib/util/steps';
	import Badge from './Badge.svelte';
	import Button from './Button.svelte';
	import Dot from './Dot.svelte';
	import Icon from './Icon.svelte';
	import LoginRequestCard from './vault/LoginRequestCard.svelte';
	import ChoiceCard, { type ChoiceCardState } from './cards/ChoiceCard.svelte';
	import type { ChoiceOption } from '$lib/bots/types';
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
	let showAll = $state(false);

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
		once: 'Allow once',
		session: 'Allow this session',
		always: 'Always allow',
		deny: 'Deny'
	};
	const DONE: Record<string, string> = { session: 'Allowed for this session', always: 'Always allowed' };

	const priv = $derived(approval.privileged);
	const exact = $derived(approval.command ?? (priv ? [priv.verb, ...(priv.args ?? [])].join(' ') : ''));
	// fold anything longer than two short lines
	const longCommand = $derived(exact.split('\n').length > 2 || exact.length > 160);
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
	const consequence = $derived(clarify ? null : consequenceOf(exact, { privileged, sideEffect: info?.sideEffect ?? false }));

	// the one line that says what the agent wants to do
	const actionLine = $derived(info?.action ?? (approval.summary || (exact ? 'Run a command' : 'Continue')));

	const statusText = $derived(
		approval.status === 'approved'
			? (DONE[approval.answer ?? ''] ?? 'Approved')
			: approval.status === 'denied'
				? 'Denied'
				: clarify && approval.answer !== undefined
					? 'Answered'
					: 'Resolved'
	);

	// ---- ChoiceCard (design system v2): the same decisions as lettered rows ----
	const heading = $derived(clarify ? 'A question for you' : privileged ? 'System change: needs your approval' : 'Needs your approval');
	const choiceOptions = $derived.by((): ChoiceOption[] => {
		if (clarify) return [...new Set(approval.options ?? [])].map((o) => ({ value: o, label: o }));
		return choices.map((c) => ({
			value: c,
			label: LABEL[c],
			tone: c === 'deny' ? ('danger' as const) : ('default' as const),
			ariaLabel: `${LABEL[c]}: ${approval.summary}`
		}));
	});
	let choiceState = $state<ChoiceCardState>('open');
	/** a row was picked: the hub call runs inside the ChoiceCard (pending, then an inline error on failure) */
	async function pick(value: string) {
		if (clarify) {
			const t = value.trim();
			if (!t) return;
			await api.respond(taskId, { approval_id: approval.approval_id, decision: 'answer', text: t });
			live.markApproval(taskId, approval.approval_id, 'closed', { answer: t });
		} else {
			const choice = value as ApprovalChoice;
			await api.respond(taskId, {
				approval_id: approval.approval_id,
				decision: choice === 'deny' ? 'deny' : 'approve',
				choice
			});
			live.markApproval(taskId, approval.approval_id, choice === 'deny' ? 'denied' : 'approved', { answer: choice });
		}
		// the rows are gone now: keep keyboard focus inside the conversation
		await tick();
		card?.focus();
	}
	/** the typed clarify answer (own form so its test ids and "Send answer" stay as they were) */
	async function answerTyped() {
		const t = reply.trim();
		if (!t || busy) return;
		busy = 'answer';
		choiceState = 'pending';
		try {
			await pick(t);
		} catch (e) {
			choiceState = 'open';
			toast.err(e);
		} finally {
			busy = null;
		}
	}
	const cmdId = $derived(`approval-cmd-${approval.approval_id}`);
	const clamp = 'display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;';
</script>

{#if !pending && !loginForm}
	<!-- settled: one quiet line -->
	<div
		bind:this={card}
		tabindex="-1"
		class="flex min-w-0 items-center gap-2 py-1 text-sm text-subtle outline-none focus-visible:outline-2"
		data-testid={clarify ? 'clarify' : 'approval'}
		data-kind={approval.kind ?? 'approval'}
		data-tool={approval.tool ?? ''}
		data-state="resolved"
		data-child-task={asker ? taskId : undefined}
	>
		<Icon name={approval.status === 'denied' ? 'x' : 'check'} size={14} class="shrink-0 {approval.status === 'denied' ? 'text-danger' : 'text-done'}" />
		<span class="shrink-0 text-muted">{statusText}</span>
		{#if clarify && approval.answer}
			<span class="min-w-0 truncate" data-testid="clarify-answer">{approval.answer}</span>
		{:else}
			<span class="min-w-0 truncate" data-testid="approval-summary" title={exact || approval.summary}>{actionLine}</span>
		{/if}
		{#if asker}<span class="shrink-0 text-xs" data-testid="approval-asker">{asker} asks</span>{/if}
	</div>
{:else if loginForm}
	<div
		bind:this={card}
		tabindex="-1"
		role={pending ? 'alert' : undefined}
		class="rise rounded-card border border-border-strong bg-surface p-4 outline-none focus-visible:outline-2 {compact ? 'p-3' : ''}"
		data-testid="clarify"
		data-kind={approval.kind ?? 'approval'}
		data-tool={approval.tool ?? ''}
		data-state={pending ? 'pending' : 'resolved'}
		data-child-task={asker ? taskId : undefined}
	>
		<div class="flex flex-wrap items-center gap-2">
			<Dot state={pending ? 'waiting' : 'done'} />
			<span class="eyebrow">{pending ? 'A question for you' : statusText}</span>
			{#if asker}<span class="rounded-full border border-border px-2 py-px text-xs text-muted" data-testid="approval-asker">{asker} asks</span>{/if}
			{#if approval.source === 'schedule'}<span class="rounded-full border border-border px-2 py-px text-xs text-subtle">From a scheduled job</span>{/if}
		</div>
		<p class="mt-2 whitespace-pre-wrap break-words border-l-2 border-border pl-3 text-sm italic text-muted {compact ? '' : 'sm:text-base'}" data-testid="approval-summary"><span class="not-italic text-subtle">{app.agentName} says: </span>{approval.summary}</p>
		<LoginRequestCard {taskId} {approval} {compact} />
	</div>
{:else}
	<!-- pending: the v2 ChoiceCard (lettered rows); the wrapper keeps the alert role and test ids -->
	<div
		bind:this={card}
		tabindex="-1"
		role="alert"
		class="outline-none focus-visible:outline-2"
		data-testid={clarify ? 'clarify' : 'approval'}
		data-kind={approval.kind ?? 'approval'}
		data-tool={approval.tool ?? ''}
		data-state="pending"
		data-child-task={asker ? taskId : undefined}
	>
		<ChoiceCard
			title={heading}
			options={choiceOptions}
			onpick={pick}
			bind:state={choiceState}
			{compact}
			listTestId={clarify ? undefined : 'approval-choices'}
			class={privileged || consequence?.tone === 'err' ? 'border-border-strong' : ''}
		>
			{#if asker || approval.source === 'schedule' || consequence}
				<div class="mt-1.5 flex flex-wrap items-center gap-2">
					{#if asker}<span class="rounded-full border border-border px-2 py-px text-xs text-muted" data-testid="approval-asker">{asker} asks</span>{/if}
					{#if approval.source === 'schedule'}<span class="rounded-full border border-border px-2 py-px text-xs text-subtle">From a scheduled job</span>{/if}
					{#if consequence}
						<span class="ml-auto" data-testid="approval-consequence" data-tone={consequence.tone}><Badge tone={consequence.tone}>{consequence.label}</Badge></span>
					{/if}
				</div>
			{/if}

			{#if info}
				<p class="mt-2.5 flex items-center gap-2 {compact ? 'text-sm' : 'text-base'}" data-testid="approval-action">
					<Icon name={info.icon} size={16} class="shrink-0 text-muted" />
					<span class="font-medium">{info.action}</span>
					<span class="rounded-full bg-raised px-2 py-px text-xs text-subtle">{info.connector}</span>
				</p>
			{/if}
			<p class="whitespace-pre-wrap break-words {info ? 'mt-1 text-sm text-muted' : `mt-2 font-medium ${compact ? 'text-sm' : 'text-base'}`}" data-testid="approval-summary">{approval.summary}</p>

			{#if rows.length}
				<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 rounded-ctl bg-bg px-3 py-2.5 text-sm" data-testid="approval-details">
					{#each rows as r (r.label)}
						<dt class="text-subtle">{r.label}</dt>
						<dd class="max-h-48 min-w-0 overflow-y-auto whitespace-pre-wrap break-words">{r.value}</dd>
					{/each}
				</dl>
			{/if}
			{#if privileged && privRows.length}
				<dl class="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 rounded-ctl bg-bg px-3 py-2.5 text-sm" data-testid="privileged-details">
					{#each privRows as r (r.label)}
						<dt class="text-subtle">{r.label}</dt>
						<dd class="min-w-0 whitespace-pre-wrap break-words font-mono text-[12.5px]" style="letter-spacing:0">{r.value}</dd>
					{/each}
				</dl>
				{#if priv?.detail}
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre
						class="mt-2 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-ctl bg-bg px-3 py-2 font-mono text-[12.5px]"
						style="letter-spacing:0"
						tabindex="0"
						data-testid="privileged-content"
						aria-label="Full content to be written">{priv.detail}</pre>
				{/if}
			{/if}

			{#if exact && !clarify}
				<div class="mt-3 rounded-ctl bg-bg">
					<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
					<pre
						id={cmdId}
						class="whitespace-pre-wrap break-all px-3 py-2 font-mono text-[12.5px] leading-relaxed text-fg-2 {showAll ? 'max-h-72 overflow-y-auto' : ''}"
						style="letter-spacing:0;{longCommand && !showAll ? clamp : ''}"
						tabindex="0"
						data-testid="approval-command"
						aria-label="Command">{exact}</pre>
					{#if longCommand}
						<button
							type="button"
							class="pressable flex w-full items-center gap-1 border-t border-border px-3 py-1.5 text-xs text-subtle hover:text-fg"
							aria-expanded={showAll}
							aria-controls={cmdId}
							data-testid="approval-command-toggle"
							onclick={() => (showAll = !showAll)}
						>
							<Icon name="chevron-down" size={12} class="transition-transform {showAll ? 'rotate-180' : ''}" />
							{showAll ? 'Show less' : 'Show all'}
						</button>
					{/if}
				</div>
			{/if}

			{#snippet footer()}
				{#if clarify}
					<form
						class="mt-2 flex items-end gap-2"
						onsubmit={(e) => {
							e.preventDefault();
							void answerTyped();
						}}
					>
						<textarea
							bind:value={reply}
							rows="2"
							aria-label="Your answer"
							placeholder={approval.options?.length ? 'Or type your own answer' : 'Type your answer'}
							data-testid="clarify-input"
							onkeydown={(e) => {
								if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
									e.preventDefault();
									void answerTyped();
								}
							}}
							class="min-h-[44px] w-full resize-none rounded-ctl border border-input-border bg-bg px-3 py-2 text-base text-fg placeholder:text-subtle hover:border-input-border-hover focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent"
						></textarea>
						<Button variant="primary" size="sm" type="submit" label="Send answer" loading={busy === 'answer'} disabled={busy !== null || choiceState === 'pending' || !reply.trim()}>Send</Button>
					</form>
				{/if}
			{/snippet}
		</ChoiceCard>
	</div>
{/if}
