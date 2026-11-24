<script lang="ts">
	// Kit: WorkCard in every state (PR, routine run, helpers, progress) and SystemLine in every kind.
	import type { BotLook, WorkItem, WorkState } from '$lib/bots/types';
	import WorkCard from '$lib/components/cards/WorkCard.svelte';
	import SystemLine from '$lib/components/cards/SystemLine.svelte';

	const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
	const bots: Record<string, { name: string; look: BotLook }> = {
		eng: { name: 'Rankem Engineer', look: { shape: 'blob', color: 9 } },
		ana: { name: 'Analytics Agent', look: { shape: 'orb', color: 1 } },
		coder: { name: 'Coder', look: { shape: 'hex', color: 6 } },
		ops: { name: 'Night Ops', look: { shape: 'diamond', color: 7 } }
	};

	let last = $state('');
	const onaction = (v: string) => (last = v);

	const pr: WorkItem = {
		id: 'pr',
		title: 'Fix: bubble tap',
		state: 'done',
		where: 'fix/bubble-tap',
		stats: '± 11 files +439 −17',
		startedAt: ago(42),
		finishedAt: ago(19),
		detail: 'Tapping a bubble on mobile now opens the action sheet instead of selecting text. Added a long-press guard and two tests.',
		actions: [
			{ label: 'View PR', value: 'view-pr', primary: true },
			{ label: 'Open folder', value: 'open-folder' }
		]
	};
	const routine: WorkItem = {
		id: 'routine',
		title: 'Overnight PRs + TestFlight',
		state: 'running',
		where: 'Routine · on first vps',
		startedAt: ago(3),
		detail: 'Checking open PRs for review comments, then building the TestFlight bundle.'
	};
	const long =
		'Looked through the last 30 days of signups. Most drop-off happens after the email step: 41% never click the link. The ones who do convert at 3× the rate of the Google path. I compared the copy of both emails, checked deliverability in the Postmark dashboard, and found that Outlook users land in spam about a third of the time. Suggested fixes are a shorter subject, a plain-text part, and sending from the root domain.';

	const states: { state: WorkState; title: string; extra?: Partial<WorkItem> }[] = [
		{ state: 'queued', title: 'Draft the weekly changelog', extra: { where: 'Cloud' } },
		{ state: 'running', title: 'Research signup drop-off', extra: { where: 'Agent 3', stats: '2 findings', startedAt: ago(7), detail: long } },
		{
			state: 'waiting',
			title: 'Approve 3 write actions on the billing sheet',
			extra: {
				where: 'on first vps',
				startedAt: ago(12),
				detail: 'I want to update three rows in “Billing 2026”. Nothing changes until you say so.',
				actions: [
					{ label: 'Review', value: 'review', primary: true },
					{ label: 'Hold', value: 'hold' }
				]
			}
		},
		{ state: 'done', title: 'Summarise the support inbox', extra: { stats: '3 findings', startedAt: ago(30), finishedAt: ago(26) } },
		{
			state: 'failed',
			title: 'Deploy the landing page',
			extra: {
				where: 'Coolify',
				startedAt: ago(9),
				finishedAt: ago(8),
				detail: 'Build failed: missing env var PUBLIC_HUB_URL.',
				actions: [
					{ label: 'Retry', value: 'retry', primary: true },
					{ label: 'Show log', value: 'log' }
				]
			}
		},
		{ state: 'stopped', title: 'Crawl competitor pricing pages', extra: { where: 'Cloud', startedAt: ago(60), finishedAt: ago(55) } }
	];
	const cards = states.map((s, i) => ({ id: `s${i}`, title: s.title, state: s.state, ...s.extra }) as WorkItem);

	const helpers: { item: WorkItem; bot: { name: string; look: BotLook } }[] = [
		{ item: { id: 'h1', title: 'Read the PR diff and list risky files', state: 'done', where: 'Agent 1', startedAt: ago(5), finishedAt: ago(4) }, bot: bots.coder },
		{ item: { id: 'h2', title: 'Run the unit tests on the branch', state: 'running', where: 'Agent 2', startedAt: ago(2) }, bot: bots.eng },
		{ item: { id: 'h3', title: 'Check the analytics events still fire after the change', state: 'waiting', where: 'Agent 3' }, bot: bots.ana },
		{ item: { id: 'h4', title: 'Write release notes', state: 'queued' }, bot: bots.ops },
		{ item: { id: 'h5', title: 'Screenshot the new flow', state: 'failed', where: 'Agent 5', startedAt: ago(6), finishedAt: ago(5) }, bot: bots.coder }
	];

	// progress demo: creeps up while the page is open
	let progress = $state(0.35);
	$effect(() => {
		const id = setInterval(() => (progress = progress >= 1 ? 0.1 : Math.min(1, progress + 0.05)), 1200);
		return () => clearInterval(id);
	});
	const migrating: WorkItem = {
		id: 'mig',
		title: 'Copy 1,240 notes into shared memory',
		state: 'running',
		where: 'Mission · cycle 3',
		startedAt: ago(1)
	};
</script>

{#snippet findings()}
	<ul class="flex flex-col gap-1 text-sm text-fg-2">
		<li class="flex gap-2"><span class="text-subtle" aria-hidden="true">•</span>41% never click the email link</li>
		<li class="flex gap-2"><span class="text-subtle" aria-hidden="true">•</span>Outlook sends a third of them to spam</li>
	</ul>
{/snippet}

{#snippet exchange()}
	<div class="flex flex-col gap-2">
		<p><span class="font-medium text-fg">You → Rankem Engineer</span> <span class="text-fg-2">Can you check why the bubble tap selects text?</span></p>
		<p><span class="font-medium text-fg">Rankem Engineer</span> <span class="text-fg-2">Found it: the long-press handler fires on touchstart. Opening a PR.</span></p>
	</div>
{/snippet}

{#snippet lines()}
	<SystemLine kind="messaged" bots={[bots.eng]} at={ago(14)} />
	<SystemLine kind="message_from" bots={[bots.ana]} at={ago(12)} />
	<SystemLine kind="exchange" count={2} bots={[bots.ana, bots.eng]} at={ago(10)} expandable>
		{@render exchange()}
	</SystemLine>
	<SystemLine kind="exchange" count={2} bots={[bots.eng]} at={ago(9)} expandable open>
		{@render exchange()}
	</SystemLine>
	<SystemLine kind="routine_created" text="Overnight PRs" at={ago(8)} />
	<SystemLine kind="routine_ran" text="quiet" at={ago(6)} />
	<SystemLine kind="rollover" at={ago(4)} />
	<SystemLine kind="joined" bots={[bots.coder]} at={ago(2)} />
	<SystemLine kind="note" text="Moved to “first vps” because Cloud hit its daily cap" />
{/snippet}

<div class="flex flex-col gap-10">
	<div>
		<h3 class="mb-3 text-label text-muted">Work cards · every state</h3>
		<p class="meta mb-3" aria-live="polite">Last action: {last || 'none'}</p>
		<div class="grid gap-3 md:grid-cols-2">
			<WorkCard item={pr} bot={bots.eng} {onaction} />
			<WorkCard item={routine} bot={bots.ops} {onaction} />
			{#each cards as c, i (c.id)}
				{#if c.state === 'done'}
					<WorkCard item={c} bot={bots.ana} {onaction}>{@render findings()}</WorkCard>
				{:else}
					<WorkCard item={c} bot={i % 2 ? bots.coder : undefined} {onaction} />
				{/if}
			{/each}
			<WorkCard item={migrating} bot={bots.ops} {progress} />
			<WorkCard item={{ ...migrating, id: 'mig2', state: 'done', finishedAt: new Date().toISOString(), title: 'Copied 1,240 notes' }} progress={1} />
		</div>
	</div>

	<div>
		<h3 class="mb-3 text-label text-muted">Helpers · compact</h3>
		<div class="flex max-w-col flex-col gap-1.5">
			{#each helpers as h (h.item.id)}
				<WorkCard item={h.item} bot={h.bot} compact onopen={() => (last = `open ${h.item.id}`)} />
			{/each}
			<WorkCard item={{ id: 'h6', title: 'Static row (no onopen) with progress', state: 'running', startedAt: ago(1) }} compact progress={0.6} />
		</div>
	</div>

	<div>
		<h3 class="mb-3 text-label text-muted">System lines · every kind</h3>
		<div class="flex max-w-col flex-col gap-1 rounded-card border border-border py-3">
			{@render lines()}
		</div>
	</div>

	<div>
		<h3 class="mb-3 text-label text-muted">Narrow column · 375px</h3>
		<div class="flex w-[375px] max-w-full flex-col gap-3 rounded-card border border-border bg-bg p-3">
			<WorkCard item={{ ...pr, title: 'Fix: bubble tap opens text selection instead of the action sheet on iOS' }} bot={bots.eng} {onaction} />
			<WorkCard item={cards[2]} bot={bots.ana} {onaction} />
			{#each helpers.slice(0, 3) as h (h.item.id)}
				<WorkCard item={h.item} bot={h.bot} compact />
			{/each}
			{@render lines()}
		</div>
	</div>
</div>
