<script lang="ts">
	import { onMount } from 'svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';

	type St = 'waiting' | 'running' | 'done';
	interface Lane {
		title: string;
		steps: string[];
		/** progress gained per tick, so lanes finish at different times */
		rate: number;
		/** ticks before the lane starts */
		delay: number;
		progress: number;
	}

	const seed: Omit<Lane, 'progress'>[] = [
		{ title: 'Keyword research', steps: ['Pulling search terms', 'Grouping by intent', 'Ranking opportunities'], rate: 7, delay: 0 },
		{ title: 'Technical audit', steps: ['Crawling 214 pages', 'Checking Core Web Vitals', 'Listing broken links'], rate: 5, delay: 1 },
		{ title: 'Competitor gaps', steps: ['Finding top 5 rivals', 'Comparing content', 'Noting missing topics'], rate: 6, delay: 2 },
		{ title: 'On-page fixes', steps: ['Rewriting titles', 'Drafting meta descriptions', 'Fixing heading order'], rate: 4, delay: 3 },
		{ title: 'Backlinks', steps: ['Reading the link profile', 'Spotting toxic links', 'Shortlisting outreach'], rate: 5.5, delay: 2 },
		{ title: 'Report', steps: ['Waiting for the others', 'Writing seo-report.pdf'], rate: 9, delay: 12 }
	];

	const plan = [
		'Research keywords and search intent',
		'Audit the site and its competitors',
		'Fix on-page issues and review backlinks',
		'Write a report with quick wins first'
	];

	let lanes = $state<Lane[]>(seed.map((l) => ({ ...l, progress: 0 })));
	let tick = $state(0);
	let paused = $state(false);
	let steerOpen = $state(false);

	function statusOf(l: Lane): St {
		if (l.progress >= 100) return 'done';
		if (tick < l.delay) return 'waiting';
		return 'running';
	}
	function stepOf(l: Lane): string {
		if (l.progress >= 100) return 'Done';
		if (tick < l.delay) return 'Queued';
		const i = Math.min(l.steps.length - 1, Math.floor((l.progress / 100) * l.steps.length));
		return l.steps[i];
	}
	const doneCount = $derived(lanes.filter((l) => l.progress >= 100).length);

	function step() {
		tick += 1;
		// demo choreography: the "Technical audit" card pauses for a moment, then a steer lands
		paused = tick >= 9 && tick < 14;
		steerOpen = tick >= 11 && tick < 16;
		const othersDone = lanes.slice(0, 5).every((l) => l.progress >= 100);
		for (const l of lanes) {
			if (tick < l.delay || l.progress >= 100) continue;
			if (l.title === 'Technical audit' && paused) continue;
			if (l.title === 'Report' && !othersDone && l.progress >= 30) continue;
			l.progress = Math.min(100, l.progress + l.rate * (0.6 + Math.random() * 0.8));
		}
		if (lanes.every((l) => l.progress >= 100) && tick > 40) {
			// loop the demo after a short rest
			setTimeout(reset, 2600);
			tick = -1000;
		}
	}
	function reset() {
		lanes = seed.map((l) => ({ ...l, progress: 0 }));
		tick = 0;
		paused = false;
		steerOpen = false;
	}

	onMount(() => {
		const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
		if (reduce) {
			// static, mid-run snapshot
			tick = 6;
			const snap = [100, 62, 80, 44, 71, 18];
			lanes.forEach((l, i) => (l.progress = snap[i]));
			return;
		}
		const id = setInterval(step, 700);
		return () => clearInterval(id);
	});
</script>

<div class="preview relative mx-auto w-full max-w-4xl px-6" aria-hidden="true">
	<div class="preview-halo pointer-events-none absolute inset-x-10 -top-6 bottom-0 -z-10 rounded-[32px]"></div>

	<div class="overflow-hidden rounded-xl border border-border bg-surface shadow-pop">
		<!-- window chrome -->
		<div class="flex items-center gap-3 border-b border-border px-4 py-2.5">
			<div class="flex gap-1.5">
				<span class="h-2.5 w-2.5 rounded-full bg-raised"></span>
				<span class="h-2.5 w-2.5 rounded-full bg-raised"></span>
				<span class="h-2.5 w-2.5 rounded-full bg-raised"></span>
			</div>
			<div class="flex items-center gap-2 text-xs text-subtle">
				<span class="h-1.5 w-1.5 rounded-full bg-accent"></span>
				maya · SEO pass
			</div>
			<div class="ml-auto flex items-center gap-1.5 text-xs text-subtle">
				<Icon name="layers" size={13} />
				{doneCount}/{lanes.length} done
			</div>
		</div>

		<div class="space-y-5 p-5 sm:p-6">
			<!-- user message -->
			<div class="ml-auto w-fit max-w-[85%] rounded-xl bg-raised px-4 py-2 text-base">
				Do a full SEO pass for abc.com
			</div>

			<!-- agent plan -->
			<div class="flex gap-3">
				<span class="mt-1.5 h-2 w-2 shrink-0 rounded-full bg-accent"></span>
				<div class="min-w-0 flex-1">
					<p class="text-sm text-muted">
						On it. I’ll split this into six parallel tasks and pull it together in one report.
					</p>
					<ol class="mt-2.5 space-y-1 border-l border-border pl-4 text-sm">
						{#each plan as p, i (p)}
							<li class="flex items-center gap-2 text-muted">
								<span class="w-4 text-xs tabular-nums text-subtle">{i + 1}</span>
								{p}
							</li>
						{/each}
					</ol>
				</div>
			</div>

			<!-- subagent grid -->
			<div class="grid gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
				{#each lanes as l (l.title)}
					{@const st = statusOf(l)}
					{@const isPaused = l.title === 'Technical audit' && paused && st === 'running'}
					<div
						class="lane rounded-lg border bg-bg p-3 transition-colors duration-300 {isPaused
							? 'border-waiting'
							: st === 'running'
								? 'border-border-strong'
								: 'border-border'}"
					>
						<div class="flex items-center gap-2">
							<Dot state={isPaused ? 'waiting' : st === 'waiting' ? 'idle' : st} size={7} pulse={st === 'running' && !isPaused} />
							<span class="truncate text-sm font-medium">{l.title}</span>
							<span class="ml-auto text-xs tabular-nums text-subtle">{Math.round(l.progress)}%</span>
						</div>
						<p class="mt-1.5 truncate text-xs {st === 'running' && !isPaused ? 'shimmer' : 'text-subtle'}">
							{isPaused ? 'Paused' : stepOf(l)}
						</p>
						<div class="mt-2.5 h-1 overflow-hidden rounded-full bg-raised">
							<div
								class="bar h-full rounded-full {st === 'done' ? 'bg-done' : isPaused ? 'bg-waiting' : 'bg-accent'}"
								style="width:{l.progress}%"
							></div>
						</div>
						{#if st === 'running'}
							<div class="mt-2.5 flex items-center gap-1.5">
								<span
									class="inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-[11px] text-muted"
								>
									<Icon name="compose" size={11} /> Steer
								</span>
								<span
									class="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] {isPaused
										? 'border-waiting text-waiting'
										: 'border-border text-muted'}"
								>
									<Icon name={isPaused ? 'retry' : 'stop'} size={11} />
									{isPaused ? 'Resume' : 'Pause'}
								</span>
							</div>
						{/if}
					</div>
				{/each}
			</div>

			<!-- steer message -->
			<div
				class="steer flex items-center gap-2 rounded-lg border border-border bg-bg px-3 py-2 text-sm transition-all duration-500 {steerOpen
					? 'opacity-100'
					: 'opacity-0'}"
			>
				<Icon name="chat" size={14} class="text-subtle" />
				<span class="text-subtle">To Technical audit:</span>
				<span class="truncate">skip the /blog archive, focus on product pages</span>
			</div>
		</div>
	</div>
</div>

<style>
	.preview-halo {
		background: radial-gradient(60% 50% at 50% 0%, var(--accent-soft), transparent 70%);
		filter: blur(20px);
	}
	.bar {
		transition: width 650ms var(--ease);
	}
	@media (prefers-reduced-motion: reduce) {
		.bar {
			transition: none;
		}
	}
</style>
