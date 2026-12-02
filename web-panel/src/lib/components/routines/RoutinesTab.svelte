<script lang="ts">
	// The "Routines" tab of a bot's right panel: the bot's routines, and one routine's editor with
	// run history and webhook triggers. Talks to the hub itself, so the panel only has to mount it:
	//   <RoutinesTab botId={bot.id} botName={bot.name} />
	// Live: routine_updated / routine_deleted / routine_run events keep the list and history fresh.
	import { onMount, untrack } from 'svelte';
	import { api } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { routineBody } from '$lib/api/routines';
	import type { NewTrigger, Routine, RoutineTrigger } from '$lib/bots/types';
	import { mergeRun, routinesLive, type RoutineEvent } from '$lib/state/routines.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import RoutineEditor from './RoutineEditor.svelte';
	import RoutineList from './RoutineList.svelte';
	import { browserTz, type EditableRoutine } from './schedule';

	interface Props {
		botId: string;
		/** for the "Created by …" banner */
		botName?: string;
		/** viewer timezone for schedule text; the browser's when omitted */
		tz?: string;
		/** open straight into a routine's editor ('new' = a blank one); used by the panel Overview */
		initialOpen?: string;
	}
	let { botId, botName, tz, initialOpen }: Props = $props();

	let routines = $state<Routine[]>([]);
	let triggers = $state<Record<string, RoutineTrigger[]>>({});
	let loading = $state(true);
	let loadError = $state('');
	/** a routine id, 'new' for the unsaved draft, or null for the list */
	let open = $state<string | null>(null);
	let draft = $state<EditableRoutine | null>(null);
	let saving = $state(false);
	let saveError = $state('');

	const current = $derived(open && open !== 'new' ? (routines.find((r) => r.id === open) ?? null) : draft);
	const sorted = $derived(
		[...routines].sort((a, b) => Number(b.enabled) - Number(a.enabled) || a.name.localeCompare(b.name))
	);

	function put(r: Routine) {
		const old = routines.find((x) => x.id === r.id);
		// events and list calls carry no run list: keep what we have
		const merged: Routine = { ...r, ...(r.runs ? {} : old?.runs ? { runs: old.runs } : {}) };
		routines = old ? routines.map((x) => (x.id === r.id ? merged : x)) : [...routines, merged];
	}

	async function loadAll() {
		loading = true;
		loadError = '';
		try {
			const list = await api.routines(botId);
			routines = list;
			loading = false;
			// the last result of each routine, for the dot in the list
			await Promise.all(
				list.map(async (r) => {
					try {
						const runs = await api.routineRuns(r.id, 8);
						routines = routines.map((x) => (x.id === r.id ? { ...x, runs } : x));
					} catch {
						/* the dot is optional */
					}
				})
			);
		} catch (e) {
			loadError = errMessage(e);
		} finally {
			loading = false;
		}
	}

	async function openRoutine(r: Routine) {
		saveError = '';
		open = r.id;
		try {
			const [full, trg] = await Promise.all([api.routine(r.id), api.routineTriggers(r.id)]);
			triggers = { ...triggers, [r.id]: trg };
			put({ ...full, runs: full.runs ?? r.runs });
		} catch (e) {
			toast.err(e);
		}
	}
	function back() {
		open = null;
		draft = null;
		saveError = '';
	}
	function add() {
		saveError = '';
		draft = {
			id: '',
			botId,
			name: '',
			instruction: '',
			schedules: [{ cron: '0 9 * * *', tz: tz ?? browserTz() }],
			enabled: true,
			createdBy: 'user',
			quiet: true
		};
		open = 'new';
	}

	async function save(r: EditableRoutine) {
		saving = true;
		saveError = '';
		try {
			if (!r.id) {
				const created = await api.createRoutine(botId, routineBody(r));
				put(created);
				draft = null;
				open = created.id;
				triggers = { ...triggers, [created.id]: [] };
				toast.ok(`Created “${created.name}”.`);
			} else {
				put(await api.saveRoutine(r));
				toast.ok('Saved.');
			}
		} catch (e) {
			saveError = errMessage(e);
		} finally {
			saving = false;
		}
	}
	async function toggle(id: string, enabled: boolean) {
		try {
			put(await api.setRoutineEnabled(id, enabled));
		} catch (e) {
			toast.err(e);
			throw e;
		}
	}
	async function remove(id: string) {
		try {
			if (id) await api.deleteRoutine(id);
			routines = routines.filter((r) => r.id !== id);
			back();
			toast.ok('Routine deleted.');
		} catch (e) {
			saveError = errMessage(e);
		}
	}
	async function test(id: string) {
		if (!id) throw new Error('Save the routine first.');
		const run = await api.testRoutine(id);
		routines = routines.map((r) => (r.id === id ? { ...r, runs: mergeRun(r.runs, run) } : r));
	}

	async function addTrigger(routineId: string, b: { name: string; secret?: string }): Promise<NewTrigger> {
		const made = await api.createTrigger(routineId, b);
		triggers = { ...triggers, [routineId]: [...(triggers[routineId] ?? []), made.trigger] };
		return made;
	}
	async function flipTrigger(routineId: string, t: RoutineTrigger, enabled: boolean) {
		try {
			const next = await api.updateTrigger(t.id, { enabled });
			triggers = { ...triggers, [routineId]: (triggers[routineId] ?? []).map((x) => (x.id === t.id ? next : x)) };
		} catch (e) {
			toast.err(e);
		}
	}
	async function rateTrigger(routineId: string, t: RoutineTrigger, perHour: number) {
		try {
			const next = await api.updateTrigger(t.id, { per_hour: perHour });
			triggers = { ...triggers, [routineId]: (triggers[routineId] ?? []).map((x) => (x.id === t.id ? next : x)) };
		} catch (e) {
			toast.err(e);
		}
	}
	async function dropTrigger(routineId: string, t: RoutineTrigger) {
		try {
			await api.deleteTrigger(t.id);
			triggers = { ...triggers, [routineId]: (triggers[routineId] ?? []).filter((x) => x.id !== t.id) };
		} catch (e) {
			toast.err(e);
		}
	}

	function onLive(e: RoutineEvent) {
		untrack(() => {
			if (e.kind === 'updated') {
				if (e.routine.botId === botId) put(e.routine);
			} else if (e.kind === 'deleted') {
				routines = routines.filter((r) => r.id !== e.id);
				if (open === e.id) back();
			} else if (routines.some((r) => r.id === e.routineId)) {
				routines = routines.map((r) => (r.id === e.routineId ? { ...r, runs: mergeRun(r.runs, e.run) } : r));
			}
		});
	}

	onMount(() => {
		void loadAll().then(() => {
			if (!initialOpen || loadError) return;
			if (initialOpen === 'new') add();
			else {
				const r = routines.find((x) => x.id === initialOpen);
				if (r) void openRoutine(r);
			}
		});
		return routinesLive.subscribe(onLive);
	});
</script>

<div class="flex min-w-0 flex-col" data-testid="routines-tab">
	{#if loading}
		<div class="flex justify-center py-10 text-subtle" role="status" aria-label="Loading routines"><Spinner size={18} /></div>
	{:else if loadError}
		<div class="flex flex-col items-start gap-3 px-3 py-4" data-testid="routines-error">
			<p class="text-sm text-danger" role="alert">{loadError}</p>
			<Button size="sm" variant="secondary" onclick={loadAll}>Try again</Button>
		</div>
	{:else if open && current}
		<RoutineEditor
			routine={current}
			{botName}
			{tz}
			{saving}
			error={saveError}
			onback={back}
			onsave={save}
			ondelete={() => remove(current.id)}
			ontest={() => test(current.id)}
			ontoggle={current.id ? (on) => toggle(current.id, on) : undefined}
			triggers={triggers[current.id] ?? []}
			ontriggeradd={current.id ? (b) => addTrigger(current.id, b) : undefined}
			ontriggertoggle={(t, on) => flipTrigger(current.id, t, on)}
			ontriggerrate={(t, n) => rateTrigger(current.id, t, n)}
			ontriggerdelete={(t) => dropTrigger(current.id, t)}
		/>
	{:else}
		<RoutineList routines={sorted} {tz} selectedId={open} onopen={openRoutine} onadd={add} />
	{/if}
</div>
