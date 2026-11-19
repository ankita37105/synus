<script lang="ts">
	import Icon from '$lib/components/Icon.svelte';
	import type { IconName } from '$lib/components/Icon.svelte';

	interface UseCase {
		id: string;
		label: string;
		icon: IconName;
		title: string;
		body: string;
		prompt: string;
		steps: string[];
	}

	const cases: UseCase[] = [
		{
			id: 'growth',
			label: 'Founders & marketers',
			icon: 'globe',
			title: 'SEO and content, without the busywork',
			body: 'Research keywords and competitors, then draft posts, landing copy and reports you can download as Word, PDF or Markdown.',
			prompt:
				'Find 10 keywords our competitors rank for that we don’t, then draft a blog post for the best one.',
			steps: ['Searched the web for competitor pages', 'Compared keyword gaps', 'Drafted the post as a .docx']
		},
		{
			id: 'dev',
			label: 'Developers',
			icon: 'code',
			title: 'Build it, ship it, on your server',
			body: 'The agent writes code, runs tests and commands, and sets up nginx and HTTPS on your VPS, asking you before each system change.',
			prompt: 'Build a small landing page for my app and deploy it to my server with HTTPS.',
			steps: ['Wrote the page and ran the build', 'Asked to install nginx (approved)', 'Site live with an HTTPS certificate']
		},
		{
			id: 'ops',
			label: 'Ops',
			icon: 'activity',
			title: 'Monitoring, backups and scheduled jobs',
			body: 'Set jobs on a schedule and the results land in a chat on your server. Anything risky still waits for your approval.',
			prompt: 'Every morning at 7, check my website is up and back up the database. Tell me if anything fails.',
			steps: ['Created a daily schedule', 'Checked the site: up', 'Saved today’s backup']
		},
		{
			id: 'research',
			label: 'Research',
			icon: 'search',
			title: 'Reports you can actually use',
			body: 'Ask a question and get a sourced answer, or a finished file: a PDF brief, a slide deck or a spreadsheet of findings.',
			prompt: 'Research the top 5 open-source vector databases and give me a comparison as a PDF.',
			steps: ['Read docs and benchmarks', 'Built a comparison table', 'Wrote a 3-page PDF report']
		}
	];

	let active = $state(cases[0].id);
	const current = $derived(cases.find((c) => c.id === active) ?? cases[0]);
	let tabEls: HTMLButtonElement[] = $state([]);

	function onKey(e: KeyboardEvent, i: number) {
		let next = -1;
		if (e.key === 'ArrowRight' || e.key === 'ArrowDown') next = (i + 1) % cases.length;
		else if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') next = (i - 1 + cases.length) % cases.length;
		else if (e.key === 'Home') next = 0;
		else if (e.key === 'End') next = cases.length - 1;
		if (next < 0) return;
		e.preventDefault();
		active = cases[next].id;
		tabEls[next]?.focus();
	}
</script>

<section id="use-cases" class="relative" aria-labelledby="use-cases-title">
	<div class="mx-auto w-full max-w-5xl px-6 py-24 sm:py-28">
		<div class="max-w-2xl">
			<p class="eyebrow">Use cases</p>
			<h2 id="use-cases-title" class="mt-3 text-[clamp(28px,4.2vw,40px)] font-semibold leading-[1.1] tracking-tighter">
				One agent, many jobs.
			</h2>
			<p class="mt-5 max-w-lg text-[16px] leading-relaxed text-muted">
				Describe the outcome in plain words. Your agent plans the steps, does the work, and shows you
				each one as it happens.
			</p>
		</div>

		<div
			role="tablist"
			aria-label="Use cases"
			class="mt-10 flex max-w-full gap-1 overflow-x-auto rounded-full border border-border p-1 sm:inline-flex"
		>
			{#each cases as c, i (c.id)}
				<button
					bind:this={tabEls[i]}
					type="button"
					role="tab"
					id="uc-tab-{c.id}"
					aria-selected={active === c.id}
					aria-controls="uc-panel"
					tabindex={active === c.id ? 0 : -1}
					class="pressable inline-flex h-9 shrink-0 items-center gap-2 whitespace-nowrap rounded-full px-4 text-label {active === c.id
						? 'bg-raised text-fg'
						: 'text-muted hover:text-fg'}"
					onclick={() => (active = c.id)}
					onkeydown={(e) => onKey(e, i)}
				>
					<Icon name={c.icon} size={15} />
					{c.label}
				</button>
			{/each}
		</div>

		<div
			id="uc-panel"
			role="tabpanel"
			aria-labelledby="uc-tab-{current.id}"
			tabindex="0"
			class="mt-6 rounded-xl border border-border bg-surface"
		>
			{#key current.id}
				<div class="uc-in grid gap-8 p-6 sm:p-8 md:grid-cols-[1fr_1.15fr] md:items-center">
					<div>
						<span class="flex h-10 w-10 items-center justify-center rounded-full border border-border text-muted">
							<Icon name={current.icon} size={18} />
						</span>
						<h3 class="mt-5 text-title">{current.title}</h3>
						<p class="mt-2 text-base leading-relaxed text-muted">{current.body}</p>
					</div>

					<figure class="uc-chat relative rounded-xl border border-border bg-bg p-5">
						<figcaption class="sr-only">Example prompt</figcaption>
						<p class="eyebrow mb-3">Try asking</p>
						<blockquote class="ml-auto w-fit max-w-[92%] rounded-xl bg-raised px-4 py-2.5 text-base">
							“{current.prompt}”
						</blockquote>
						<ul class="mt-5 space-y-2 border-l border-border pl-4 text-sm" aria-label="Example steps">
							{#each current.steps as s, si (s)}
								<li class="uc-step flex items-center gap-2.5 text-muted" style="animation-delay:{120 + si * 90}ms">
									<Icon name="check" size={14} class="text-subtle" />
									{s}
								</li>
							{/each}
						</ul>
					</figure>
				</div>
			{/key}
		</div>
	</div>
</section>

<style>
	.uc-in {
		animation: rise 260ms var(--ease) both;
	}
	.uc-step {
		animation: rise 300ms var(--ease) both;
	}
	.uc-chat {
		background-image: linear-gradient(160deg, var(--accent-soft), transparent 45%);
	}
	@media (prefers-reduced-motion: reduce) {
		.uc-in,
		.uc-step {
			animation: none;
		}
	}
</style>
