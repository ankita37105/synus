<script lang="ts">
	// The bot-first shell, assembled from the v2 parts: sidebar | chat | right panel.
	// Static sample data only; Phase 1 wires this to the hub.
	import BotListItem from '$lib/components/bots/BotListItem.svelte';
	import BotTile from '$lib/components/bots/BotTile.svelte';
	import FolderHeader from '$lib/components/bots/FolderHeader.svelte';
	import ChannelListItem from '$lib/components/bots/ChannelListItem.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import RightPanel from '$lib/components/shell/RightPanel.svelte';
	import PanelSection from '$lib/components/shell/PanelSection.svelte';
	import PanelEmpty from '$lib/components/shell/PanelEmpty.svelte';
	import RoutineList from '$lib/components/routines/RoutineList.svelte';
	import WorkCard from '$lib/components/cards/WorkCard.svelte';
	import SystemLine from '$lib/components/cards/SystemLine.svelte';
	import ChoiceCard from '$lib/components/cards/ChoiceCard.svelte';
	import ComposerV2 from '$lib/components/composer/ComposerV2.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import type { BotSummary, ChannelSummary, Routine } from '$lib/bots/types';

	const now = new Date();
	const ago = (min: number) => new Date(now.getTime() - min * 60_000).toISOString();

	const bots: BotSummary[] = [
		{ id: 'cos', name: 'Chief of Staff', label: 'Front door', look: { shape: 'orb', color: 1 }, status: 'idle', preview: 'Morning brief is ready: 3 things need you.', lastAt: ago(4), pinned: true },
		{ id: 'res', name: 'Research Desk', label: 'Research', look: { shape: 'blob', color: 6 }, status: 'running', lastAt: ago(1), pinned: true },
		{ id: 'eng', name: 'Ship It', label: 'Engineering', look: { shape: 'hex', color: 7 }, status: 'waiting', preview: 'PR is ready, want me to merge?', lastAt: ago(12), unread: 2, pinned: true },
		{ id: 'inbox', name: 'Inbox Triage', label: 'Email', look: { shape: 'petal', color: 4 }, status: 'idle', preview: 'Nothing urgent since 9:05.', lastAt: ago(90), folderId: 'ops' },
		{ id: 'seo', name: 'SEO Scout', label: 'Marketing', look: { shape: 'spark', color: 3 }, status: 'idle', preview: 'Weekly ranking report posted.', lastAt: ago(60 * 26), folderId: 'ops' },
		{ id: 'bug', name: 'Bug Repro', label: 'QA', look: { shape: 'diamond', color: 2 }, status: 'error', preview: 'Staging login failed twice.', lastAt: ago(200), folderId: 'eng' },
		{ id: 'docs', name: 'Docs Auditor', look: { shape: 'square', color: 5 }, status: 'offline', preview: 'Server offline since yesterday.', lastAt: ago(60 * 30), folderId: 'eng' }
	];
	const channel: ChannelSummary = {
		id: 'launch',
		name: 'launch-week',
		members: [bots[0], bots[1], bots[2], bots[4]],
		preview: 'Ship It: release notes drafted.',
		lastAt: ago(8),
		unread: 1
	};
	const routines: Routine[] = [
		{ id: 'r1', botId: 'cos', name: 'Morning brief', instruction: '', schedules: [{ cron: '30 8 * * 1-5' }], enabled: true, createdBy: 'user', runs: [{ id: 'x', at: ago(30), outcome: 'posted' }] },
		{ id: 'r2', botId: 'cos', name: 'Unanswered asks', instruction: '', schedules: [{ cron: '*/15 * * * *' }], enabled: true, createdBy: 'user', runs: [{ id: 'y', at: ago(5), outcome: 'quiet' }] },
		{ id: 'r3', botId: 'cos', name: 'Friday self-review', instruction: '', schedules: [{ cron: '0 16 * * 5' }], enabled: false, createdBy: 'bot' }
	];

	let selected = $state('cos');
	let folds = $state<Record<string, boolean>>({ ops: false, eng: false, hidden: true });
	let tab = $state('routines');
	const pinned = bots.filter((b) => b.pinned);
	const inFolder = (f: string) => bots.filter((b) => b.folderId === f);
	const cur = $derived(bots.find((b) => b.id === selected) ?? bots[0]);
	const tabs = [
		{ id: 'routines', label: 'Routines', count: 3 },
		{ id: 'threads', label: 'Threads' },
		{ id: 'helpers', label: 'Helpers', count: 2 },
		{ id: 'files', label: 'Files' },
		{ id: 'settings', label: 'Settings' }
	];
</script>

<div
	class="flex h-[760px] overflow-hidden rounded-card border border-border bg-bg"
	data-testid="kit-shell"
>
	<!-- sidebar -->
	<aside class="flex w-sidebar2 shrink-0 flex-col border-r border-border bg-sidebar">
		<div class="flex items-center gap-2 px-3 pb-2 pt-3">
			<span class="text-label">Synus</span>
			<span class="flex-1"></span>
			<button class="grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover" aria-label="New bot or channel">
				<Icon name="plus" size={16} />
			</button>
		</div>
		<div class="px-3 pb-2">
			<div class="flex h-9 items-center gap-2 rounded-ctl bg-surface px-3 text-sm text-subtle">
				<Icon name="search" size={14} /> Search
			</div>
		</div>
		<div class="grid grid-cols-3 justify-items-center gap-1 px-2 pb-2">
			{#each pinned as b (b.id)}
				<BotTile bot={b} selected={selected === b.id} onclick={() => (selected = b.id)} />
			{/each}
		</div>
		<div class="flex-1 overflow-y-auto px-2 pb-2">
			<FolderHeader name="Ops" count={inFolder('ops').length + 1} collapsed={folds.ops} ontoggle={() => (folds.ops = !folds.ops)} />
			{#if !folds.ops}
				<ChannelListItem {channel} selected={selected === 'launch'} onclick={() => (selected = 'launch')} {now} />
				{#each inFolder('ops') as b (b.id)}
					<BotListItem bot={b} selected={selected === b.id} onclick={() => (selected = b.id)} {now} />
				{/each}
			{/if}
			<FolderHeader name="Engineering" count={inFolder('eng').length} collapsed={folds.eng} ontoggle={() => (folds.eng = !folds.eng)} />
			{#if !folds.eng}
				{#each inFolder('eng') as b (b.id)}
					<BotListItem bot={b} selected={selected === b.id} onclick={() => (selected = b.id)} {now} />
				{/each}
			{/if}
			<FolderHeader name="Hidden bots" count={4} collapsed={folds.hidden} ontoggle={() => (folds.hidden = !folds.hidden)} />
		</div>
		<div class="flex items-center gap-2 border-t border-border px-3 py-3 text-sm">
			<span class="grid h-7 w-7 place-items-center rounded-full bg-raised text-micro">SR</span>
			<span class="flex-1 truncate">Sam Rivera</span>
			<Icon name="sliders" size={16} class="text-muted" />
		</div>
	</aside>

	<!-- chat -->
	<section class="flex min-w-0 flex-1 flex-col">
		<header class="flex h-12 shrink-0 items-center gap-2 border-b border-border px-4">
			<BotAvatar look={cur.look} size="sm" status={cur.status} />
			<span class="text-label">{cur.name}</span>
			{#if cur.label}<span class="rounded-full bg-raised px-2 py-0.5 text-micro text-muted">{cur.label}</span>{/if}
		</header>
		<div class="flex-1 overflow-y-auto">
			<div class="mx-auto flex max-w-col flex-col gap-3 px-4 py-6">
				<p class="text-center text-micro text-subtle">Today 8:30 AM</p>
				<div class="max-w-[85%] self-start rounded-[18px] bg-bubble-bot px-4 py-2.5">
					Morning! Three things need you today: the Harbor renewal call at 9:30, a PR waiting to merge, and a refund to approve.
				</div>
				<div class="max-w-[85%] self-start rounded-[18px] bg-bubble-bot px-4 py-2.5">
					I drafted the Harbor follow-up; it is in your Gmail drafts.
				</div>
				<SystemLine kind="messaged" bots={[{ name: 'Ship It', look: bots[2].look }]} />
				<SystemLine kind="exchange" count={2} bots={[{ name: 'Ship It', look: bots[2].look }, { name: 'Research Desk', look: bots[1].look }]} />
				<WorkCard
					bot={{ name: 'Ship It', look: bots[2].look }}
					item={{ id: 'pr', title: 'Fix: retry keeps selected files', state: 'waiting', where: 'first vps', stats: '± 6 files +212 −31', startedAt: ago(40), actions: [{ label: 'View PR', value: 'pr', primary: true }, { label: 'Open folder', value: 'folder' }] }}
				/>
				<div class="max-w-[85%] self-end rounded-[18px] bg-bubble-user px-4 py-2.5 text-on-bubble-user">
					Merge it if checks pass. And what about the refund?
				</div>
				<ChoiceCard
					title="Approve this refund?"
					subtitle="T-A1: accidental upgrade, no usage. I won't reply until you pick."
					options={[
						{ value: 'yes', label: 'Refund and cancel' },
						{ value: 'hold', label: 'Hold for now' },
						{ value: 'deny', label: 'Deny', tone: 'danger' }
					]}
					onpick={() => {}}
				/>
				<SystemLine kind="routine_created" text="Friday self-review" />
			</div>
		</div>
		<div class="mx-auto w-full max-w-col px-4 pb-4">
			<ComposerV2 botName={cur.name} {bots} onsend={() => {}} />
		</div>
	</section>

	<!-- right panel -->
	<RightPanel {tabs} bind:active={tab} mode="docked" onsettings={() => (tab = 'settings')}>
		{#snippet children(id)}
			{#if id === 'routines'}
				<RoutineList {routines} onopen={() => {}} onadd={() => {}} />
			{:else if id === 'helpers'}
				<PanelSection title="Working now">
					<div class="flex flex-col gap-2">
						<WorkCard compact item={{ id: 'h1', title: 'Read 14 competitor pages', state: 'running', where: 'Agent 1', startedAt: ago(3) }} />
						<WorkCard compact item={{ id: 'h2', title: 'Draft comparison table', state: 'queued', where: 'Agent 2' }} />
					</div>
				</PanelSection>
			{:else}
				<PanelEmpty line="Nothing here yet." hint="This tab fills in Phase 1." />
			{/if}
		{/snippet}
	</RightPanel>
</div>
