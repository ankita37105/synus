<script lang="ts">
	// One task on the Fleet page: face, title, where it runs, helpers and its state in words.
	// The whole row is a link to the chat.
	import type { FleetTask } from '$lib/api/types';
	import AgentFace from '$lib/components/agents/AgentFace.svelte';
	import { STATUS_WORD, bucket, helpersText } from './fleet';

	interface Props {
		task: FleetTask;
		/** the other dimension: the project when grouped by server, the server when grouped by project */
		sub: string;
	}
	let { task, sub }: Props = $props();
	const b = $derived(bucket(task));
	const word = $derived(task.needs_you ? 'Needs you' : STATUS_WORD[task.status]);
	const helpers = $derived(helpersText(task));
	const tone = $derived(
		b === 'needs' ? 'var(--st-waiting)' : task.status === 'failed' ? 'var(--st-error)' : b === 'working' ? 'var(--text-2)' : 'var(--subtle)'
	);
</script>

<a
	href="/chat/{encodeURIComponent(task.thread_id)}"
	class="fleet-row flex h-full items-center gap-3 rounded-md px-3 transition-colors duration-fast hover:bg-hover"
	data-testid="fleet-task"
	data-status={task.status}
>
	<AgentFace id={task.id} name={task.title} status={task.needs_you ? 'waiting' : task.status} size={28} cut="var(--bg)" />
	<span class="min-w-0 flex-1">
		<span class="block truncate text-sm text-fg">{task.title}</span>
		<span class="meta block truncate">{[sub, helpers].filter(Boolean).join(' · ')}</span>
	</span>
	<span class="meta shrink-0" style="color:{tone}">{word}</span>
</a>
