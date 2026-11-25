<script lang="ts">
	// Kit: the Phase 6 pieces from local data (no requests): Board, BoardTab, WorkLogTab, BriefCard
	// (full and quiet) and the BriefSettings control.
	import type { BoardItem, Brief, WorkLogEntry } from '$lib/api/board';
	import { board } from '$lib/state/board.svelte';
	import Board from '$lib/components/board/Board.svelte';
	import BoardTab from '$lib/components/board/BoardTab.svelte';
	import WorkLogTab from '$lib/components/board/WorkLogTab.svelte';
	import BriefCard from '$lib/components/board/BriefCard.svelte';
	import Switch from '$lib/components/Switch.svelte';

	const t = Math.floor(Date.now() / 1000);
	const item = (n: number, title: string, status: BoardItem['status'], assignee: string, reason = ''): BoardItem => ({
		id: `kit_${n}`,
		board_id: 'kit-board',
		title,
		status,
		assignee_bot_id: assignee,
		blocked_reason: reason,
		ref: '',
		sort: n,
		created_at: t - 1000 + n,
		updated_at: t - 100
	});
	board.demo(
		'kit-board',
		{ id: 'kit-board', kind: 'project', name: 'Launch' },
		[
			item(1, 'Draft the launch checklist', 'todo', 'kit_a'),
			item(2, 'Review open pull requests', 'in_progress', 'kit_b'),
			item(3, 'Publish the changelog', 'blocked', 'kit_a', 'Waiting for the API key'),
			item(4, 'Set up the project', 'done', 'kit_b')
		],
		[
			{ id: 'kit_a', name: 'Scout', avatar: { shape: 'hex', color: 5 } },
			{ id: 'kit_b', name: 'Writer', avatar: { shape: 'blob', color: 9 } }
		]
	);

	const logs: WorkLogEntry[] = [
		{ id: 'k1', kind: 'task', origin: 'user', title: 'Summarise the inbox', status: 'done', summary: 'Found 3 emails that need a reply.', at: t - 600, thread_id: '', task_id: '' },
		{ id: 'k2', kind: 'routine_run', origin: 'routine', title: 'Overnight PRs', status: 'done', summary: 'Nothing new to review.', at: t - 3 * 3600, thread_id: '', task_id: '' },
		{ id: 'k3', kind: 'bot_link', origin: 'bot', title: 'Asked Scout for the checklist', status: 'done', summary: '', at: t - 26 * 3600, thread_id: '', task_id: '' },
		{ id: 'k4', kind: 'board', title: 'Moved "Publish the changelog" to Blocked', status: 'blocked', summary: 'Waiting for the API key', at: t - 27 * 3600, thread_id: '', task_id: '' }
	];
	const full: Brief = {
		since: t - 86400,
		generated_at: t - 300,
		quiet: false,
		sections: {
			happened: [{ kind: 'task', title: 'Summarised your inbox', text: 'Found 3 emails that need a reply.', bot_id: 'kit_a', at: t - 600 }],
			needs_you: [{ kind: 'approval', title: 'Deploy to staging', text: 'Waiting for your answer', bot_id: 'kit_b', at: t }],
			blocked: [{ kind: 'blocked', title: 'Publish the changelog', text: 'Waiting for the API key', bot_id: 'kit_a', at: t }]
		}
	};
	const quiet: Brief = { since: t - 86400, generated_at: t - 300, quiet: true, sections: { happened: [], needs_you: [], blocked: [] } };
	let on = $state(true);
</script>

<div class="flex flex-col gap-8">
	<div><h3 class="mb-2 text-label text-muted">Board</h3><Board boardId="kit-board" showTitle /></div>
	<div class="grid gap-6 md:grid-cols-2">
		<div class="w-full max-w-[360px]"><h3 class="mb-2 text-label text-muted">BoardTab (right panel)</h3><BoardTab boardId="kit-board" /></div>
		<div class="w-full max-w-[360px]"><h3 class="mb-2 text-label text-muted">WorkLogTab</h3><WorkLogTab botId="kit_a" entries={logs} /></div>
	</div>
	<div class="grid gap-6 md:grid-cols-2">
		<div><h3 class="mb-2 text-label text-muted">BriefCard</h3><BriefCard brief={full} /></div>
		<div><h3 class="mb-2 text-label text-muted">BriefCard, quiet</h3><BriefCard brief={quiet} /></div>
	</div>
	<div>
		<h3 class="mb-2 text-label text-muted">Brief settings (switch; the real control loads from the hub)</h3>
		<div class="flex items-center gap-2.5"><Switch checked={on} label="Send a daily brief" onchange={(v) => (on = v)} /><span class="text-sm">Daily brief</span></div>
	</div>
</div>
