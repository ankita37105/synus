<script lang="ts">
	// Start a new agent on a running task, or retry a finished one with an edited goal and
	// (optionally) another model. Submits through agents.spawn / agents.retry only.
	import type { SubAgent } from '$lib/api/types';
	import { agents, agentsPanel } from '$lib/state/agents.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { AUTO_MODEL } from '$lib/state/runtarget';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';
	import Textarea from '../Textarea.svelte';
	import { isTaskOpen, sweepModal } from './meta';

	interface Props {
		taskId: string;
		retryOf?: SubAgent | null;
		open: boolean;
		onclose: () => void;
	}
	let { taskId, retryOf = null, open, onclose }: Props = $props();

	const MODEL_RE = /^[A-Za-z0-9._:/@-]{1,128}$/;
	const runes = (s: string) => [...s].length;
	const uid = `sp${Math.random().toString(36).slice(2, 9)}`;

	// destroyed while open (its owner remounted): take the portaled dialog with it
	$effect(() => () => sweepModal(uid));

	const task = $derived(live.tasks[taskId]);
	const taskModel = $derived(task?.model && task.model !== 'auto' ? task.model : '');
	const finished = $derived(!isTaskOpen(task));
	const retry = $derived(!!retryOf);

	let goal = $state('');
	let name = $state('');
	let model = $state('');
	let context = $state('');
	let showContext = $state(false);
	let tried = $state(false);
	let sending = $state(false);

	// (re)fill the form each time the modal opens
	let wasOpen = false;
	$effect(() => {
		if (open && !wasOpen) {
			goal = retryOf?.goal ?? '';
			name = '';
			// an Auto chat starts helpers on Auto too; otherwise the task's own model
			model = retryOf?.model || (task?.auto ? '' : taskModel);
			context = '';
			showContext = false;
			tried = false;
		}
		wasOpen = open;
	});

	// the roster: models this task already uses, then the user's own models (hub keys first, as
	// those are the ones an Auto chat hands its helpers). Picks only fill the field; it stays editable.
	const roster = $derived.by(() => {
		const out: { model: string; label: string }[] = [];
		const seen = new Set<string>();
		const add = (model: string, label = '') => {
			const m = model.trim();
			if (!m || m === AUTO_MODEL || seen.has(m) || !MODEL_RE.test(m)) return;
			seen.add(m);
			out.push({ model: m, label });
		};
		if (taskModel) add(taskModel, 'This task');
		for (const a of agents.list(taskId)) if (a.model && a.kind !== 'task') add(a.model);
		const mine = app.models.filter((m) => !m.pool && !m.auto && m.model !== AUTO_MODEL);
		for (const m of [...mine.filter((m) => m.storage === 'hub'), ...mine.filter((m) => m.storage !== 'hub')]) add(m.model, m.label);
		return out;
	});
	const QUICK = 6;
	const isAuto = $derived(!model.trim() || model.trim().toLowerCase() === AUTO_MODEL);

	const errors = $derived({
		goal: !goal.trim() ? 'Say what the agent should do.' : runes(goal) > 8000 ? 'At most 8000 characters.' : '',
		name: runes(name) > 60 ? 'At most 60 characters.' : '',
		model: model.trim() && !MODEL_RE.test(model.trim()) ? 'Letters, digits and . _ : / @ - only (up to 128).' : '',
		context: runes(context) > 8000 ? 'At most 8000 characters.' : ''
	});
	const valid = $derived(!errors.goal && !errors.name && !errors.model && !errors.context);

	async function submit(e?: Event) {
		e?.preventDefault();
		tried = true;
		if (!valid || finished || sending) return;
		sending = true;
		try {
			// Auto = send no model: the server picks (its helper default, or the Auto roster)
			const m = isAuto ? '' : model.trim();
			const made = retryOf
				? await agents.retry(taskId, retryOf.id, {
						...(goal.trim() !== retryOf.goal ? { goal: goal.trim() } : {}),
						...(m && m !== retryOf.model ? { model: m } : {}),
						...(context.trim() ? { context: context.trim() } : {})
					})
				: await agents.spawn(taskId, {
						goal: goal.trim(),
						...(name.trim() ? { name: name.trim() } : {}),
						...(m ? { model: m } : {}),
						...(context.trim() ? { context: context.trim() } : {})
					});
			if (made) {
				toast.ok(retryOf ? `Retrying as ${made.name}` : `${made.name} started`);
				agentsPanel.show(taskId, made.id);
				onclose();
			}
		} finally {
			sending = false;
		}
	}

	async function copyGoal() {
		try {
			await navigator.clipboard.writeText(goal);
			toast.ok('Goal copied. Paste it into a new message.');
		} catch {
			toast.err('Could not copy to the clipboard.');
		}
	}
</script>

<Modal
	{open}
	title={retry ? `Retry ${retryOf?.name ?? 'agent'}` : 'New agent'}
	description={retry
		? 'Starts a fresh agent with this goal. The old one stays in the list for reference.'
		: 'Adds an agent to this task. When it finishes, its summary goes to the main agent.'}
	width="max-w-xl"
	{onclose}
>
	<span data-modal-owner={uid} hidden></span>
	<form id="{uid}-form" class="space-y-4" onsubmit={submit} data-testid="spawn-agent-form">
		{#if finished}
			<div class="rounded-md border border-border bg-surface px-3 py-2.5 text-sm text-muted" role="note" data-testid="spawn-finished">
				This task has finished, so it cannot take new agents. Send the goal as a new message in this chat instead.
			</div>
		{/if}
		{#if retryOf?.error}
			<p class="rounded-md border border-border px-3 py-2 text-sm text-danger">Last attempt: {retryOf.error}</p>
		{/if}
		<Textarea label="Goal" rows={5} bind:value={goal} placeholder="What should this agent do?" error={tried ? errors.goal : ''} />
		{#if !retry}
			<Input label="Name (optional)" bind:value={name} placeholder="Agent {agents.list(taskId).length + 1}" error={errors.name} />
		{/if}
		<div class="flex flex-col gap-1.5">
			<label class="label" for="{uid}-model">Model</label>
			<div class="flex flex-wrap gap-1.5" role="group" aria-label="Quick model picks" data-testid="spawn-model-picks">
				{#each [{ model: '', label: 'Auto: the server picks' }, ...roster.slice(0, QUICK)] as r (r.model || 'auto')}
					{@const on = r.model ? !isAuto && model.trim() === r.model : isAuto}
					<button
						type="button"
						class="pressable inline-flex h-7 max-w-[14rem] items-center gap-1 rounded-full border px-2.5 text-xs {on
							? 'border-transparent bg-inverse text-on-inverse'
							: 'border-border text-muted hover:border-border-strong hover:text-fg'}"
						aria-pressed={on}
						title={r.label || r.model}
						data-model={r.model || 'auto'}
						onclick={() => (model = r.model)}
					>
						<span class="truncate {r.model ? 'font-mono' : 'font-medium'}">{r.model || 'Auto'}</span>
					</button>
				{/each}
			</div>
			<input
				id="{uid}-model"
				list="{uid}-models"
				bind:value={model}
				autocomplete="off"
				spellcheck="false"
				placeholder="Auto"
				aria-describedby="{uid}-model-hint"
				aria-invalid={errors.model ? 'true' : undefined}
				class="pressable h-10 w-full rounded-md border bg-transparent px-3 font-mono text-sm text-fg placeholder:text-subtle hover:border-fg focus:border-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-accent {errors.model
					? 'border-danger'
					: 'border-[var(--input-border)]'}"
				data-testid="spawn-model"
			/>
			<datalist id="{uid}-models">
				{#each roster as r (r.model)}<option value={r.model}>{r.label}</option>{/each}
			</datalist>
			<p id="{uid}-model-hint" class="text-sm {errors.model ? 'text-danger' : 'text-subtle'}">
				{errors.model || (isAuto ? 'Auto lets the server choose a model for this agent.' : 'Or type any model name the server can use.')}
			</p>
		</div>
		{#if showContext}
			<Textarea label="Extra context (optional)" rows={4} bind:value={context} placeholder="Facts, links or constraints the agent should know" error={errors.context} />
		{:else}
			<button type="button" class="pressable text-sm text-muted underline-offset-2 hover:text-fg hover:underline" onclick={() => (showContext = true)}>+ Add context</button>
		{/if}
		<!-- Enter in a single-line field submits -->
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Submit</button>
	</form>
	{#snippet footer()}
		{#if finished}
			<Button variant="ghost" onclick={copyGoal} disabled={!goal.trim()}>Copy goal</Button>
		{/if}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button
			variant="primary"
			type="button"
			loading={sending}
			disabled={finished}
			onclick={() => submit()}
		>{retry ? 'Retry agent' : 'Start agent'}</Button>
	{/snippet}
</Modal>
