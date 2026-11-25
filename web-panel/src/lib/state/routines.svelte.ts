// Live routine events (routine_updated / routine_deleted / routine_run) from the sync stream.
// live.svelte.ts forwards them here; a mounted RoutinesTab subscribes and folds them into its list.
// A plain listener list (not reactive state) so two events in one tick are never merged away.
import type { Routine, RoutineRun } from '$lib/bots/types';
import { mapRoutine, mapRun, type WireRoutine, type WireRoutineRun } from '$lib/api/routines';
import type { StoredEvent } from '$lib/sync/types';

export type RoutineEvent =
	| { kind: 'updated'; routine: Routine }
	| { kind: 'deleted'; id: string }
	| { kind: 'run'; routineId: string; run: RoutineRun };

type Listener = (e: RoutineEvent) => void;

/** a sync event -> a typed routine event; null when it is not one or its payload is unusable */
export function routineEvent(ev: Pick<StoredEvent, 'kind' | 'payload'>): RoutineEvent | null {
	const p = ev.payload as { routine?: WireRoutine; id?: string; run?: WireRoutineRun } | null;
	if (!p) return null;
	if (ev.kind === 'routine_updated' && p.routine?.id) return { kind: 'updated', routine: mapRoutine(p.routine) };
	if (ev.kind === 'routine_deleted' && p.id) return { kind: 'deleted', id: p.id };
	if (ev.kind === 'routine_run' && p.run?.id && p.run.routine_id) return { kind: 'run', routineId: p.run.routine_id, run: mapRun(p.run) };
	return null;
}

/** put a run into a list (replace by id, else add), newest first */
export function mergeRun(list: RoutineRun[] | undefined, run: RoutineRun): RoutineRun[] {
	const rest = (list ?? []).filter((r) => r.id !== run.id);
	return [run, ...rest].sort((a, b) => Date.parse(b.at) - Date.parse(a.at));
}

class RoutinesLive {
	private listeners = new Set<Listener>();
	subscribe(fn: Listener): () => void {
		this.listeners.add(fn);
		return () => this.listeners.delete(fn);
	}
	apply(ev: StoredEvent) {
		const e = routineEvent(ev);
		if (!e) return;
		for (const l of this.listeners) l(e);
	}
}
export const routinesLive = new RoutinesLive();
