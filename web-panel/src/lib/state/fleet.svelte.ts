// Which lane (and server) a delegated task belongs to, so an approval that comes from it can say
// "vps-3 asks". PlanLanes fills this from GET /api/fleet/plans; nothing else writes it.
import type { FleetLane } from '$lib/api/types';

class FleetState {
	/** task id -> lane label */
	labels = $state<Record<string, string>>({});

	note(lanes: FleetLane[]) {
		const next = { ...this.labels };
		for (const l of lanes) if (l.task_id) next[l.task_id] = l.label;
		this.labels = next;
	}
	labelOf(taskId: string): string {
		return this.labels[taskId] ?? '';
	}
	reset() {
		this.labels = {};
	}
}

export const fleet = new FleetState();
