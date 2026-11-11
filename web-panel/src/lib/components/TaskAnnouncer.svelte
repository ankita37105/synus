<script lang="ts">
	// Tells screen-reader users when a task starts, finishes, fails or is stopped: one short sentence
	// per change in a visually hidden live region (never every streamed token).
	import type { Task } from '$lib/api/types';

	interface Props {
		tasks: Task[];
	}
	let { tasks }: Props = $props();

	let message = $state('');
	const seen = new Map<string, string>();

	$effect(() => {
		for (const t of tasks) {
			const before = seen.get(t.id);
			if (before === t.status) continue;
			seen.set(t.id, t.status);
			const name = t.title.length > 60 ? `${t.title.slice(0, 59)}…` : t.title;
			if (t.status === 'running' || t.status === 'queued') {
				// only the first sighting: queued -> running is the same task
				if (before === undefined) message = `Task started: ${name}`;
			} else if (before === undefined) {
				continue; // already finished when this chat was opened
			} else if (t.status === 'done') message = `Task finished: ${name}`;
			else if (t.status === 'failed') message = `Task failed: ${name}${t.error ? `. ${t.error}` : ''}`;
			else if (t.status === 'stopped') message = `Task stopped: ${name}`;
			else if (t.status === 'waiting') message = 'Waiting for your approval';
		}
	});
</script>

<div class="sr-only" role="status" aria-live="polite" aria-atomic="true" data-testid="task-announcer">{message}</div>
