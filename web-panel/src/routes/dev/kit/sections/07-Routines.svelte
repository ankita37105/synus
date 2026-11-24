<script lang="ts">
	// Kit: routines list, editor (panel width and wide), bot-made banner, run history, errors.
	import type { Routine } from '$lib/bots/types';
	import RoutineList from '$lib/components/routines/RoutineList.svelte';
	import RoutineEditor from '$lib/components/routines/RoutineEditor.svelte';
	import SchedulePicker from '$lib/components/routines/SchedulePicker.svelte';
	import { schedulesText, type EditableRoutine, type LegacyJob } from '$lib/components/routines/schedule';

	const tz = 'Europe/London';
	const H = 3_600_000;
	const now = Date.now();
	const iso = (offsetH: number) => new Date(now + offsetH * H).toISOString();

	let routines = $state<EditableRoutine[]>([
		{
			id: 'r1',
			botId: 'scout',
			name: 'Morning inbox check',
			instruction: 'Read new mail since yesterday. Post a short list of anything that needs a reply today. Stay quiet if nothing does.',
			schedules: [{ cron: '0 9 * * 1-5', tz }],
			enabled: true,
			createdBy: 'user',
			quiet: true,
			nextRunAt: iso(14),
			runs: [
				{ id: 'a1', at: iso(-10), outcome: 'posted', summary: 'Three emails need a reply: the lease renewal, Priya’s invoice question, and the dentist.' },
				{ id: 'a2', at: iso(-34), outcome: 'quiet', summary: 'Nothing needed a reply.' },
				{ id: 'a3', at: iso(-58), outcome: 'failed', summary: 'Mail login expired. Open the vault to sign in again.' },
				{ id: 'a4', at: iso(-60), outcome: 'posted', kind: 'test', summary: 'Test run: two emails flagged.' },
				{ id: 'a5', at: iso(-82), outcome: 'skipped', summary: 'Skipped: the previous run was still going.' },
				{ id: 'a6', at: iso(-100), outcome: 'quiet', kind: 'trigger' }
			]
		},
		{
			id: 'r2',
			botId: 'scout',
			name: 'Site uptime watch',
			instruction: 'Open synus.app and the docs site. If either is down or slow, tell me.',
			schedules: [
				{ cron: '15 9 * * *', tz },
				{ cron: '15 13,17 * * *', tz }
			],
			enabled: true,
			createdBy: 'user',
			nextRunAt: iso(2),
			runs: [{ id: 'b1', at: iso(-3), outcome: 'quiet' }]
		},
		{
			id: 'r3',
			botId: 'scout',
			name: 'Weekly spend review',
			instruction: 'Sum last week’s cloud spend. Only post if it doubled or dropped to zero.',
			schedules: [{ cron: '0 10 * * 5', tz }],
			enabled: false,
			createdBy: 'user',
			runs: [{ id: 'c1', at: iso(-200), outcome: 'failed' }]
		},
		{
			id: 'r4',
			botId: 'scout',
			name: 'Nightly PR tidy-up',
			instruction: 'Look at open pull requests older than a week. Rebase the clean ones and list the rest.',
			schedules: [{ cron: '0 3 * * *', tz }],
			enabled: false,
			createdBy: 'bot'
		}
	]);
	const legacy: LegacyJob[] = [
		{ id: 'j1', name: 'Nightly backup', schedule: 'Every day at 2:00 AM', server: 'first vps' },
		{ id: 'j2', name: 'Disk check', schedule: '0 */6 * * *', server: 'first vps' }
	];

	let selected = $state<string | null>('r1');
	const current = $derived(routines.find((r) => r.id === selected) ?? null);
	let saving = $state(false);
	let log = $state('');
	const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

	function replace(r: EditableRoutine) {
		routines = routines.map((x) => (x.id === r.id ? r : x));
	}
	async function save(r: EditableRoutine) {
		saving = true;
		await wait(600);
		replace(r);
		saving = false;
		log = `Saved “${r.name}”: ${schedulesText(r.schedules, tz)}`;
	}
	async function toggle(id: string, enabled: boolean) {
		await wait(200);
		const r = routines.find((x) => x.id === id);
		if (r) replace({ ...r, enabled });
	}
	async function test() {
		await wait(900);
	}
	function remove(id: string) {
		routines = routines.filter((r) => r.id !== id);
		if (selected === id) selected = null;
		log = 'Deleted.';
	}
	function add() {
		const r: EditableRoutine = {
			id: `n${Date.now()}`,
			botId: 'scout',
			name: '',
			instruction: '',
			schedules: [{ cron: '0 9 * * *', tz }],
			enabled: true,
			createdBy: 'user'
		};
		routines = [...routines, r];
		selected = r.id;
	}

	const botMade = $derived(routines.find((r) => r.id === 'r4'));
	const invalid: EditableRoutine = {
		id: 'bad',
		botId: 'scout',
		name: '',
		instruction: '',
		schedules: [{ cron: '0 25 * * *', tz }],
		enabled: true,
		createdBy: 'user'
	};
</script>

<div class="flex flex-col gap-10">
	<div class="grid gap-6 lg:grid-cols-[360px_1fr]">
		<div class="flex flex-col gap-2">
			<p class="meta">List (panel width) · click a row</p>
			<div class="w-panel max-w-full rounded-lg border border-border bg-sidebar p-1">
				<RoutineList
					{routines}
					{tz}
					selectedId={selected}
					onopen={(r) => (selected = r.id)}
					onadd={add}
					{legacy}
					onmove={(j) => (log = `Move “${j.name}” to a routine`)}
				/>
			</div>
			<p class="meta">Empty</p>
			<div class="w-panel max-w-full rounded-lg border border-border bg-sidebar p-1">
				<RoutineList id="routines-empty" routines={[]} onadd={() => {}} />
			</div>
			{#if log}<p class="text-sm text-muted" role="status">{log}</p>{/if}
		</div>

		<div class="flex flex-col gap-2">
			<p class="meta">Editor (panel width, 360px)</p>
			<div class="w-panel max-w-full overflow-hidden rounded-lg border border-border bg-panel">
				{#if current}
					<RoutineEditor
						routine={current}
						botName="Scout"
						{tz}
						{saving}
						onsave={save}
						ontoggle={(on) => toggle(current.id, on)}
						ontest={test}
						ondelete={() => remove(current.id)}
						onback={() => (selected = null)}
					/>
				{:else}
					<p class="p-4 text-sm text-subtle">Pick a routine on the left.</p>
				{/if}
			</div>
		</div>
	</div>

	<div class="flex flex-col gap-2">
		<p class="meta">Bot-made, off until enabled · wide</p>
		<div class="max-w-[720px] overflow-hidden rounded-lg border border-border bg-panel">
			{#if botMade}
				<RoutineEditor
					routine={botMade}
					botName="Scout"
					{tz}
					onsave={save}
					ontoggle={(on) => toggle(botMade.id, on)}
					ontest={test}
					ondelete={() => remove(botMade.id)}
				/>
			{/if}
		</div>
	</div>

	<div class="grid gap-6 lg:grid-cols-2">
		<div class="flex flex-col gap-2">
			<p class="meta">Validation errors and a save error (draft Active switch, no ontoggle)</p>
			<div class="w-panel max-w-full overflow-hidden rounded-lg border border-border bg-panel">
				<RoutineEditor
					routine={invalid}
					{tz}
					validateNow
					error="Couldn’t save: the hub is not reachable. Your changes are still here."
					onsave={() => {}}
					ontest={() => Promise.reject(new Error('offline'))}
					ondelete={() => {}}
				/>
			</div>
		</div>
		<div class="flex flex-col gap-2">
			<p class="meta">Schedule picker on its own: weekly, monthly, every few hours, custom</p>
			<div class="max-w-[420px]">
				<SchedulePicker
					id="kit-picker"
					tz={tz}
					schedules={[
						{ cron: '30 8 * * 1,3,5', tz },
						{ cron: '0 9 1 * *', tz },
						{ cron: '0 */4 * * *', tz: 'America/New_York' },
						{ cron: '0 9 1-7 * 1', tz }
					]}
					onchange={(list, ok) => (log = `${ok ? 'Valid' : 'Invalid'}: ${list.map((s) => s.cron).join(' | ')}`)}
				/>
			</div>
		</div>
	</div>
</div>
