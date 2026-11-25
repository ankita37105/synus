<script lang="ts">
	// "When to run": friendly rows that each turn into 5-field crons. Presets (every day, weekdays,
	// weekly on picked days, monthly on day N, every N hours, custom cron), time(s) of day, timezone,
	// and the plain-words result shown live. Several rows allowed ("Add another").
	// The rows are read from `schedules` once; remount (or change `resetKey`) to load new ones.
	import { untrack } from 'svelte';
	import type { RoutineSchedule } from '$lib/bots/types';
	import Icon from '$lib/components/Icon.svelte';
	import Select from '$lib/components/Select.svelte';
	import {
		DAY_NAMES,
		DAY_SHORT,
		HOUR_STEPS,
		PRESETS,
		WEEK_ORDER,
		browserTz,
		draftError,
		draftText,
		draftToSchedules,
		newDraft,
		schedulesToDrafts,
		timezones,
		type SchedulePreset,
		type ScheduleDraft
	} from './schedule';

	interface Props {
		schedules: RoutineSchedule[];
		/** called on every edit with all rows as crons, and whether every row is valid */
		onchange?: (schedules: RoutineSchedule[], valid: boolean) => void;
		/** show every row's error now (e.g. after a Save attempt) */
		showErrors?: boolean;
		/** default timezone for new rows; the browser's when omitted */
		tz?: string;
		disabled?: boolean;
		/** id prefix so two pickers on one page stay unique */
		id?: string;
	}
	let { schedules, onchange, showErrors = false, tz, disabled = false, id = 'sched' }: Props = $props();

	const defaultTz = untrack(() => tz) || browserTz();
	let drafts = $state<ScheduleDraft[]>(
		untrack(() => (schedules.length ? schedulesToDrafts(schedules, defaultTz) : [newDraft(defaultTz)]))
	);
	let touched = $state<Record<number, boolean>>({});
	const zones = timezones(defaultTz); // row values outside the list are added per row
	const zoneOptions = (cur: string) =>
		(zones.includes(cur) ? zones : [...zones, cur].sort()).map((z) => ({ value: z, label: z.replace(/_/g, ' ') }));

	const presetOptions = PRESETS.map((p) => ({ value: p.value, label: p.label }));
	const hourOptions = HOUR_STEPS.map((h) => ({ value: String(h), label: h === 1 ? 'Every hour' : `Every ${h} hours` }));

	// Tell the parent after each edit (not on mount, so loading a routine isn't an edit).
	let first = true;
	$effect(() => {
		const snapshot = JSON.stringify(drafts);
		if (first) {
			first = false;
			return;
		}
		untrack(() => {
			void snapshot;
			onchange?.(
				drafts.flatMap(draftToSchedules),
				drafts.every((d) => !draftError(d))
			);
		});
	});

	function setPreset(i: number, p: string) {
		const d = drafts[i]!;
		d.preset = p as SchedulePreset;
		if (d.preset === 'custom' && !d.custom.trim()) d.custom = draftToSchedules({ ...d, preset: 'daily' })[0]?.cron ?? '';
		if (d.preset !== 'custom' && d.preset !== 'hours' && d.times.length === 0) d.times = ['09:00'];
	}
	function toggleDay(i: number, day: number) {
		const d = drafts[i]!;
		d.days = d.days.includes(day) ? d.days.filter((x) => x !== day) : [...d.days, day];
		touched[i] = true;
	}
	function addRow() {
		const last = drafts[drafts.length - 1];
		drafts.push(newDraft(last?.tz || defaultTz));
	}
	function removeRow(i: number) {
		drafts.splice(i, 1);
		const next: Record<number, boolean> = {};
		for (const [k, v] of Object.entries(touched)) {
			const n = Number(k);
			if (n < i) next[n] = v;
			else if (n > i) next[n - 1] = v;
		}
		touched = next;
	}
	function addTime(i: number) {
		const d = drafts[i]!;
		const lastT = d.times[d.times.length - 1] ?? '09:00';
		const h = (Number(lastT.slice(0, 2)) + 4) % 24;
		d.times.push(`${String(h).padStart(2, '0')}${lastT.slice(2)}`);
	}
	const viewer = browserTz();
	const rid = (i: number, part: string) => `${id}-${i}-${part}`;
</script>

<div class="flex flex-col gap-3" data-testid="schedule-picker">
	{#each drafts as d, i (i)}
		{@const err = draftError(d)}
		{@const showErr = !!err && (showErrors || touched[i])}
		{@const text = draftText(d, viewer)}
		<div
			class="flex flex-col gap-3 rounded-card border p-3 {showErr ? 'border-danger' : 'border-border'}"
			role="group"
			aria-label="Schedule {i + 1}"
			data-testid="schedule-row"
		>
			<div class="flex items-end gap-2">
				<Select
					class="min-w-0 flex-1"
					label="Repeat"
					value={d.preset}
					options={presetOptions}
					onchange={(v) => setPreset(i, v)}
				/>
				{#if drafts.length > 1}
					<button
						type="button"
						class="pressable grid h-10 w-10 coarse:h-11 coarse:w-11 shrink-0 place-items-center rounded-full text-subtle hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
						aria-label="Remove schedule {i + 1}"
						data-testid="schedule-remove"
						{disabled}
						onclick={() => removeRow(i)}
					>
						<Icon name="x" size={16} />
					</button>
				{/if}
			</div>

			{#if d.preset === 'weekly'}
				<div class="flex flex-col gap-1.5">
					<span class="label" id={rid(i, 'days')}>On</span>
					<div class="flex flex-wrap gap-1" role="group" aria-labelledby={rid(i, 'days')}>
						{#each WEEK_ORDER as day (day)}
							{@const on = d.days.includes(day)}
							<button
								type="button"
								aria-pressed={on}
								aria-label={DAY_NAMES[day]}
								{disabled}
								class="pressable h-8 coarse:h-11 min-w-10 coarse:min-w-11 rounded-full px-2 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {on
									? 'bg-inverse text-on-inverse'
									: 'border border-border-strong text-muted hover:bg-hover hover:text-fg'}"
								onclick={() => toggleDay(i, day)}
							>
								{DAY_SHORT[day]}
							</button>
						{/each}
					</div>
				</div>
			{/if}

			{#if d.preset === 'monthly'}
				<div class="flex flex-col gap-1.5">
					<label class="label" for={rid(i, 'dom')}>Day of the month</label>
					<input
						id={rid(i, 'dom')}
						type="number"
						min="1"
						max="31"
						inputmode="numeric"
						{disabled}
						class="pressable h-10 coarse:h-11 w-24 rounded-ctl border border-[var(--input-border)] bg-transparent px-3 text-base text-fg hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft"
						value={d.monthDay}
						aria-describedby={showErr ? rid(i, 'err') : undefined}
						oninput={(e) => {
							d.monthDay = Number((e.currentTarget as HTMLInputElement).value);
							touched[i] = true;
						}}
					/>
				</div>
			{/if}

			{#if d.preset === 'hours'}
				<Select
					label="How often"
					value={String(d.everyHours)}
					options={hourOptions}
					hint="Runs on the hour."
					onchange={(v) => (d.everyHours = Number(v))}
				/>
			{/if}

			{#if d.preset === 'custom'}
				<div class="flex flex-col gap-1.5">
					<label class="label" for={rid(i, 'cron')}>Cron expression</label>
					<input
						id={rid(i, 'cron')}
						type="text"
						spellcheck="false"
						autocomplete="off"
						placeholder="0 9 * * 1-5"
						{disabled}
						bind:value={d.custom}
						onblur={() => (touched[i] = true)}
						aria-invalid={showErr ? 'true' : undefined}
						aria-describedby={showErr ? rid(i, 'err') : rid(i, 'cronhint')}
						data-testid="schedule-cron"
						class="pressable h-10 coarse:h-11 w-full rounded-ctl border bg-transparent px-3 font-mono text-sm text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft {showErr
							? 'border-danger'
							: 'border-[var(--input-border)]'}"
					/>
					{#if !showErr}
						<p class="text-micro text-subtle" id={rid(i, 'cronhint')}>Minute, hour, day of month, month, weekday.</p>
					{/if}
				</div>
			{/if}

			{#if d.preset !== 'custom' && d.preset !== 'hours'}
				<div class="flex flex-col gap-1.5">
					<span class="label" id={rid(i, 'times')}>At</span>
					<div class="flex flex-wrap items-center gap-2" role="group" aria-labelledby={rid(i, 'times')}>
						{#each d.times as _t, ti (ti)}
							<span class="inline-flex items-center rounded-ctl border border-[var(--input-border)] focus-within:border-accent">
								<input
									type="time"
									aria-label="Time {ti + 1}"
									{disabled}
									bind:value={d.times[ti]}
									onblur={() => (touched[i] = true)}
									class="h-9 coarse:h-11 rounded-ctl bg-transparent pl-2.5 pr-1 text-sm text-fg focus:outline-none"
								/>
								{#if d.times.length > 1}
									<button
										type="button"
										class="pressable grid h-9 w-7 coarse:h-11 coarse:w-11 place-items-center text-subtle hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-ctl"
										aria-label="Remove time {ti + 1}"
										{disabled}
										onclick={() => d.times.splice(ti, 1)}
									>
										<Icon name="x" size={13} />
									</button>
								{/if}
							</span>
						{/each}
						<button
							type="button"
							class="pressable inline-flex h-9 coarse:h-11 items-center gap-1 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
							{disabled}
							onclick={() => addTime(i)}
						>
							<Icon name="plus" size={14} /> Time
						</button>
					</div>
				</div>
			{/if}

			<Select
				label="Timezone"
				value={d.tz}
				options={zoneOptions(d.tz)}
				onchange={(v) => (d.tz = v)}
			/>

			{#if showErr}
				<p class="text-sm text-danger" id={rid(i, 'err')} role="alert" data-testid="schedule-error">{err}</p>
			{:else}
				<p class="text-sm text-fg-2" aria-live="polite" data-testid="schedule-text">
					{text || '…'}
				</p>
			{/if}
		</div>
	{/each}

	<button
		type="button"
		class="pressable inline-flex h-9 coarse:h-11 items-center gap-1.5 self-start rounded-full px-3 text-sm text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
		data-testid="schedule-add"
		{disabled}
		onclick={addRow}
	>
		<Icon name="plus" size={14} /> Add another
	</button>
</div>
