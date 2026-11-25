<script lang="ts">
	// Routine editor for the right panel (also works wide): Active switch, Delete, Test run,
	// Name, Instruction, When to run, quiet flag, next run, run history, bot-made banner,
	// and a Save/Cancel bar once something changed.
	import { tick, untrack } from 'svelte';
	import type { NewTrigger, RoutineRun, RoutineSchedule, RoutineTrigger } from '$lib/bots/types';
	import Button from '$lib/components/Button.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Input from '$lib/components/Input.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Switch from '$lib/components/agent/Switch.svelte';
	import { nextRunText } from '$lib/components/ScheduleTime';
	import SchedulePicker from './SchedulePicker.svelte';
	import TriggersSection from './TriggersSection.svelte';
	import { OUTCOME_LABEL, awaitingEnable, runTime, type EditableRoutine } from './schedule';

	interface Props {
		routine: EditableRoutine;
		/** shown in the bot-made banner: "Created by Scout" */
		botName?: string;
		onsave: (routine: EditableRoutine) => void | Promise<void>;
		ondelete: () => void | Promise<void>;
		ontest: () => void | Promise<void>;
		/**
		 * Flip Active right away (the usual case). Without it the switch is part of the draft
		 * and goes out with Save.
		 */
		ontoggle?: (enabled: boolean) => void | Promise<void>;
		/** back to the routine list (panel header ‹) */
		onback?: () => void;
		saving?: boolean;
		/** save/delete error from the parent, shown above the Save bar */
		error?: string;
		/** show field errors right away (kit and tests) */
		validateNow?: boolean;
		/** viewer timezone; the browser's when omitted */
		tz?: string;
		/** how many runs to list before "Show all" */
		historyLimit?: number;
		/**
		 * Webhook triggers: shown for a saved routine when `ontriggeradd` is given. `triggers` is the
		 * current list; add resolves with the token and URL, which are shown once.
		 */
		triggers?: RoutineTrigger[];
		ontriggeradd?: (b: { name: string; secret?: string }) => Promise<NewTrigger>;
		ontriggertoggle?: (t: RoutineTrigger, enabled: boolean) => void | Promise<void>;
		ontriggerrate?: (t: RoutineTrigger, perHour: number) => void | Promise<void>;
		ontriggerdelete?: (t: RoutineTrigger) => void | Promise<void>;
	}
	let {
		routine,
		botName,
		onsave,
		ondelete,
		ontest,
		ontoggle,
		onback,
		saving = false,
		error,
		validateNow = false,
		tz,
		historyLimit = 8,
		triggers = [],
		ontriggeradd,
		ontriggertoggle,
		ontriggerrate,
		ontriggerdelete
	}: Props = $props();

	const uid = `re${Math.random().toString(36).slice(2, 8)}`;
	const ids = {
		title: `${uid}-title`,
		instr: `${uid}-instr`,
		instrDesc: `${uid}-instr-desc`,
		when: `${uid}-when`,
		whenErr: `${uid}-when-err`,
		quiet: `${uid}-quiet`,
		quietDesc: `${uid}-quiet-desc`,
		hist: `${uid}-hist`
	};

	// ---------- draft ----------
	const sched = (list: RoutineSchedule[]) => JSON.stringify(list.map((s) => ({ cron: s.cron.trim(), tz: s.tz ?? '' })));

	let base = $state<EditableRoutine>(untrack(() => ({ ...routine })));
	let name = $state(untrack(() => routine.name));
	let instruction = $state(untrack(() => routine.instruction));
	let schedules = $state<RoutineSchedule[]>(untrack(() => routine.schedules.map((s) => ({ ...s }))));
	let schedulesValid = $state(true);
	let quiet = $state(untrack(() => !!routine.quiet));
	let enabled = $state(untrack(() => routine.enabled));
	let pickerKey = $state(0);
	let attempted = $state(untrack(() => validateNow));

	function differs(r: EditableRoutine): boolean {
		return (
			name !== r.name ||
			instruction !== r.instruction ||
			sched(schedules) !== sched(r.schedules) ||
			quiet !== !!r.quiet ||
			(!ontoggle && enabled !== r.enabled)
		);
	}
	const dirty = $derived(differs(base));
	const scheduleDirty = $derived(sched(schedules) !== sched(base.schedules));

	function load(r: EditableRoutine) {
		base = { ...r };
		name = r.name;
		instruction = r.instruction;
		schedules = r.schedules.map((s) => ({ ...s }));
		schedulesValid = true;
		quiet = !!r.quiet;
		enabled = r.enabled;
		attempted = validateNow;
		pickerKey++;
	}

	// A new routine object from the parent: load it, unless it's the same routine with edits pending
	// (then only take the live bits, e.g. Active flipped through ontoggle).
	let seen: EditableRoutine = untrack(() => routine);
	$effect(() => {
		const r = routine;
		if (r === seen) return;
		seen = r;
		untrack(() => {
			if (r.id !== base.id || !differs(base) || !differs(r)) load(r);
			else {
				base = { ...base, enabled: r.enabled };
				if (ontoggle) enabled = r.enabled;
			}
		});
	});

	// ---------- validation ----------
	const nameErr = $derived(attempted && !name.trim() ? 'Give the routine a name.' : '');
	const instrErr = $derived(
		!attempted
			? ''
			: !instruction.trim()
				? 'Say what the bot should do each time.'
				: instruction.length > 8000
					? 'Keep the instruction under 8000 characters.'
					: ''
	);
	const whenErr = $derived(attempted && schedules.length === 0 ? 'Add at least one time to run.' : '');
	const valid = $derived(
		!!name.trim() && !!instruction.trim() && instruction.length <= 8000 && schedules.length > 0 && schedulesValid
	);

	let root = $state<HTMLElement | null>(null);
	async function save() {
		attempted = true;
		if (!valid) {
			await tick();
			// first invalid field, else the first control of the first schedule row with an error
			const bad =
				root?.querySelector<HTMLElement>('[aria-invalid="true"]') ??
				root
					?.querySelector('[data-testid="schedule-error"]')
					?.closest('[data-testid="schedule-row"]')
					?.querySelector<HTMLElement>('select, input');
			bad?.focus();
			return;
		}
		await onsave({
			...base,
			name: name.trim(),
			instruction: instruction.trim(),
			schedules: schedules.map((s) => ({ ...s })),
			quiet,
			enabled
		});
	}
	function cancel() {
		load(base);
	}

	// ---------- header actions ----------
	async function toggle(next: boolean) {
		if (ontoggle) {
			enabled = next;
			try {
				await ontoggle(next);
			} catch {
				enabled = !next;
			}
		} else enabled = next;
	}

	let testing = $state(false);
	let testNote = $state<{ ok: boolean; text: string } | null>(null);
	let noteTimer: ReturnType<typeof setTimeout> | undefined;
	async function test() {
		testing = true;
		testNote = null;
		clearTimeout(noteTimer);
		try {
			await ontest();
			testNote = { ok: true, text: 'Test started. The result shows up in run history.' };
		} catch {
			testNote = { ok: false, text: 'Couldn’t start the test run. Try again.' };
		} finally {
			testing = false;
			noteTimer = setTimeout(() => (testNote = null), 5000);
		}
	}
	$effect(() => () => clearTimeout(noteTimer));

	let confirmDelete = $state(false);
	async function doDelete() {
		await ondelete();
		confirmDelete = false;
	}

	// ---------- instruction autosize ----------
	let ta = $state<HTMLTextAreaElement | null>(null);
	$effect(() => {
		void instruction;
		if (!ta) return;
		ta.style.height = 'auto';
		ta.style.height = `${Math.min(ta.scrollHeight + 2, 480)}px`;
	});

	// ---------- history ----------
	const runs = $derived([...(routine.runs ?? [])].sort((a, b) => Date.parse(b.at) - Date.parse(a.at)));
	let showAll = $state(false);
	const shownRuns = $derived(showAll ? runs : runs.slice(0, historyLimit));
	let openRun = $state<string | null>(null);
	const kindLabel = (k: RoutineRun['kind']) => (k === 'test' ? 'Test' : k === 'trigger' ? 'Trigger' : '');

	const banner = $derived(awaitingEnable(routine) && !enabled);
	const nextLine = $derived(nextRunText(enabled, routine.nextRunAt));
</script>

<div
	bind:this={root}
	class="flex min-w-0 flex-col"
	data-testid="routine-editor"
	data-dirty={dirty}
	role="region"
	aria-labelledby={ids.title}
>
	<!-- header -->
	<div class="flex items-center gap-1.5 border-b border-border px-3 py-2">
		{#if onback}
			<button
				type="button"
				class="pressable grid h-8 w-8 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
				aria-label="Back to routines"
				onclick={onback}
			>
				<Icon name="chevron-right" size={16} class="rotate-180" />
			</button>
		{/if}
		<h3 id={ids.title} class="min-w-0 flex-1 truncate text-label text-fg">Routine</h3>
		<span class="flex items-center gap-2 pr-1">
			<span class="text-sm text-muted" aria-hidden="true">{enabled ? 'Active' : 'Off'}</span>
			<Switch checked={enabled} label="Active" onchange={toggle} />
		</span>
		<button
			type="button"
			class="pressable grid h-8 w-8 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-full text-danger hover:bg-danger-soft focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
			aria-label="Delete routine"
			data-testid="routine-delete"
			onclick={() => (confirmDelete = true)}
		>
			<Icon name="trash" size={16} />
		</button>
		<button
			type="button"
			class="pressable inline-flex h-8 coarse:h-11 shrink-0 items-center gap-1.5 rounded-full bg-inverse px-3.5 text-sm font-medium text-on-inverse hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg disabled:opacity-60"
			data-testid="routine-test"
			disabled={testing}
			aria-busy={testing}
			onclick={test}
		>
			{#if testing}<Spinner size={13} />{/if}
			Test run
		</button>
	</div>

	<div class="flex flex-col gap-5 px-4 py-4">
		{#if testNote}
			<p
				class="flex items-center gap-2 rounded-card px-3 py-2 text-sm {testNote.ok
					? 'bg-done-soft text-fg'
					: 'bg-danger-soft text-fg'}"
				role="status"
				data-testid="routine-test-note"
			>
				<Icon name={testNote.ok ? 'check' : 'alert'} size={15} class={testNote.ok ? 'text-done' : 'text-danger'} />
				{testNote.text}
			</p>
		{/if}

		{#if banner}
			<div
				class="flex flex-wrap items-center gap-3 rounded-card border border-border bg-surface px-3 py-2.5"
				data-testid="routine-bot-banner"
			>
				<span class="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-raised text-muted" aria-hidden="true">
					<Icon name="bot" size={15} />
				</span>
				<p class="min-w-0 flex-1 text-sm text-fg-2">
					Created by {botName || 'the bot'} — off until you turn it on.
				</p>
				<Button size="sm" variant="primary" onclick={() => toggle(true)}>Enable</Button>
			</div>
		{/if}

		<Input label="Name" bind:value={name} placeholder="Morning inbox check" error={nameErr} />

		<div class="flex flex-col gap-1.5">
			<label for={ids.instr} class="label">Instruction</label>
			<textarea
				bind:this={ta}
				id={ids.instr}
				rows={3}
				bind:value={instruction}
				placeholder="What should the bot do each time? Say when to stay quiet."
				aria-invalid={instrErr ? 'true' : undefined}
				aria-describedby={instrErr ? ids.instrDesc : undefined}
				class="pressable min-h-[88px] w-full resize-none overflow-y-auto rounded-ctl border bg-transparent px-3 py-2.5 text-base text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft {instrErr
					? 'border-danger'
					: 'border-[var(--input-border)]'}"
			></textarea>
			{#if instrErr}<p class="text-sm text-danger" id={ids.instrDesc}>{instrErr}</p>{/if}
		</div>

		<div class="flex flex-col gap-2" role="group" aria-labelledby={ids.when} aria-describedby={whenErr ? ids.whenErr : undefined}>
			<span id={ids.when} class="label">When to run</span>
			{#key pickerKey}
				<SchedulePicker
					id="{uid}-s"
					{schedules}
					{tz}
					showErrors={attempted}
					onchange={(list, ok) => {
						schedules = list;
						schedulesValid = ok;
					}}
				/>
			{/key}
			{#if whenErr}<p class="text-sm text-danger" id={ids.whenErr}>{whenErr}</p>{/if}
		</div>

		<div class="flex items-start gap-3">
			<input
				id={ids.quiet}
				type="checkbox"
				bind:checked={quiet}
				aria-describedby={ids.quietDesc}
				class="mt-0.5 h-4 w-4 shrink-0 accent-[var(--accent)]"
				data-testid="routine-quiet"
			/>
			<div class="flex flex-col gap-0.5">
				<label for={ids.quiet} class="text-label text-fg coarse:block coarse:-my-3 coarse:py-3">Stay quiet unless something needs me</label>
				<p id={ids.quietDesc} class="text-sm text-subtle">Most runs end with nothing to say. The bot only posts when it finds something.</p>
			</div>
		</div>

		<p class="text-sm text-muted" data-testid="routine-next">
			{nextLine}{#if scheduleDirty}<span class="text-subtle"> · updates when you save</span>{/if}
		</p>

		{#if ontriggeradd && routine.id}
			<TriggersSection
				id="{uid}-t"
				{triggers}
				onadd={ontriggeradd}
				ontoggle={(t, on) => ontriggertoggle?.(t, on)}
				ondelete={(t) => ontriggerdelete?.(t)}
				onrate={ontriggerrate ? (t, n) => ontriggerrate?.(t, n) : undefined}
			/>
		{/if}

		<!-- run history -->
		<section aria-labelledby={ids.hist} class="flex flex-col gap-1">
			<h4 id={ids.hist} class="label pb-1">Run history</h4>
			{#if runs.length === 0}
				<p class="text-sm text-subtle">No runs yet. Use Test run to try it now.</p>
			{:else}
				<ul class="flex flex-col" data-testid="routine-history">
					{#each shownRuns as run (run.id)}
						{@const kind = kindLabel(run.kind)}
						{@const open = openRun === run.id}
						<li data-testid="routine-run" data-outcome={run.outcome}>
							<button
								type="button"
								class="pressable flex w-full items-center gap-2.5 rounded-ctl px-2 py-1.5 text-left hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-default disabled:hover:bg-transparent"
								aria-expanded={run.summary ? open : undefined}
								disabled={!run.summary}
								onclick={() => (openRun = open ? null : run.id)}
							>
								<span class="grid h-5 w-5 shrink-0 place-items-center" aria-hidden="true">
									{#if run.outcome === 'posted'}
										<Icon name="check" size={15} class="text-done" />
									{:else if run.outcome === 'failed'}
										<Icon name="x" size={15} class="text-danger" />
									{:else if run.outcome === 'running'}
										<Spinner size={13} />
									{:else if run.outcome === 'skipped'}
										<span class="text-sm leading-none text-muted">⦸</span>
									{:else}
										<span class="text-sm leading-none text-subtle">–</span>
									{/if}
								</span>
								<span class="sr-only">{OUTCOME_LABEL[run.outcome]},</span>
								<span class="min-w-0 flex-1 truncate font-mono text-meta text-fg-2 tabular-nums">{runTime(run.at)}</span>
								{#if kind}
									<span class="shrink-0 rounded-full bg-raised px-1.5 text-micro text-muted">{kind}</span>
								{/if}
								{#if run.summary}
									<Icon
										name="chevron-down"
										size={14}
										class="shrink-0 text-subtle transition-transform duration-fast {open ? 'rotate-180' : ''}"
									/>
								{/if}
							</button>
							{#if open && run.summary}
								<p class="ml-9 mr-2 pb-2 text-sm text-muted" data-testid="routine-run-summary">{run.summary}</p>
							{/if}
						</li>
					{/each}
				</ul>
				{#if runs.length > historyLimit}
					<button
						type="button"
						class="pressable self-start rounded-full px-2 py-1 text-sm text-muted hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
						onclick={() => (showAll = !showAll)}
					>
						{showAll ? 'Show fewer' : `Show all ${runs.length} runs`}
					</button>
				{/if}
			{/if}
		</section>
	</div>

	{#if dirty || error}
		<div
			class="sticky bottom-0 z-sticky flex flex-col gap-2 border-t border-border bg-panel px-4 py-3"
			data-testid="routine-savebar"
		>
			{#if error}<p class="text-sm text-danger" role="alert" data-testid="routine-error">{error}</p>{/if}
			{#if dirty}
				<div class="flex items-center gap-2">
					<span class="min-w-0 flex-1 text-sm text-muted">Unsaved changes</span>
					<Button size="sm" variant="ghost" onclick={cancel} disabled={saving}>Cancel</Button>
					<Button size="sm" variant="primary" loading={saving} onclick={save}>Save</Button>
				</div>
			{/if}
		</div>
	{/if}
</div>

<ConfirmModal
	open={confirmDelete}
	title="Delete this routine?"
	body="“{routine.name || 'Untitled routine'}” stops running and its run history is removed. This can’t be undone."
	confirmLabel="Delete"
	danger
	onconfirm={doDelete}
	onclose={() => (confirmDelete = false)}
/>
