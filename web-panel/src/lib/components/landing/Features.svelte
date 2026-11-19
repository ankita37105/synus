<script lang="ts">
	import Icon, { type IconName } from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';

	type Feature = {
		icon: IconName;
		title: string;
		body: string;
		wide?: boolean;
		visual?: 'server' | 'agents' | 'pools';
	};

	// Claims checked against README.md, docs/help/ and docs/SYNUS-API.md.
	const features: Feature[] = [
		{
			icon: 'server',
			title: 'Browser now, your server later',
			body: 'Start in the browser with just a model key. Connect your own VPS and your agent keeps working around the clock, with project files kept on your machine.',
			wide: true,
			visual: 'server'
		},
		{
			icon: 'terminal',
			title: 'Runs commands and deploys',
			body: 'On your server it runs commands, builds and ships apps. System changes ask for your approval first.'
		},
		{
			icon: 'globe',
			title: 'Browses with saved logins',
			body: 'Drives a real browser and signs in with logins from your vault. It can use a password but never read it.'
		},
		{
			icon: 'file',
			title: 'Research, code and files',
			body: 'Searches the web, reads pages, writes code, and creates Word documents, slides and spreadsheets.'
		},
		{
			icon: 'plug',
			title: 'Connects your apps',
			body: 'Gmail, Google Calendar, Drive, GitHub and over 150 other services from the catalog. Actions that change something ask first by default.'
		},
		{
			icon: 'users',
			title: 'Mission control for subagents',
			body: 'On your server, big jobs split into parallel subagents. Watch each one live, message it, pause, retry or stop it.',
			wide: true,
			visual: 'agents'
		},
		{
			icon: 'clock',
			title: 'Scheduled jobs',
			body: 'Ask for “every morning, check my website”. Results land in a Scheduled chat on your server.'
		},
		{
			icon: 'chat',
			title: 'Telegram and Discord',
			body: 'Talk to the agent on your server from Telegram or Discord as well as from Synus. Off until you set it up.'
		},
		{
			icon: 'layers',
			title: 'Model load balancing',
			body: 'Group your keys into a pool. Use its name like a model: requests spread across them and fail over when one errors.',
			wide: true,
			visual: 'pools'
		}
	];

	const agents = [
		{ name: 'researcher', step: 'Comparing 4 hosting plans', state: 'running' },
		{ name: 'coder', step: 'Wrote api/routes.ts', state: 'done' },
		{ name: 'deployer', step: 'Waiting for your approval', state: 'waiting' }
	] as const;

	const pool = [
		{ model: 'claude', share: 46 },
		{ model: 'gpt', share: 34 },
		{ model: 'gemini', share: 20 }
	];
</script>

<section id="features" class="relative scroll-mt-20" aria-labelledby="features-title">
	<div class="mx-auto w-full max-w-5xl px-6 py-24">
		<div class="mx-auto max-w-2xl text-center">
			<p class="eyebrow">Features</p>
			<h2 id="features-title" class="mt-3 text-[clamp(26px,4vw,36px)] font-semibold leading-tight tracking-tight">
				One agent. A lot of hands.
			</h2>
			<p class="mt-4 text-[16px] leading-relaxed text-muted">
				Built on the open-source Hermes agent. Free, with your own model key.
			</p>
		</div>

		<ul class="mt-14 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
			{#each features as f, i (f.title)}
				<li
					class="tile group relative flex flex-col overflow-hidden rounded-xl border border-border bg-surface p-6 {f.wide
						? 'lg:col-span-2'
						: ''} {f.wide && i === 0 ? 'sm:col-span-2' : ''}"
					style="--d:{i * 50}ms"
				>
					<span class="tile-glow pointer-events-none absolute inset-0" aria-hidden="true"></span>
					<span class="icon relative flex h-10 w-10 items-center justify-center rounded-lg border border-border bg-bg text-accent">
						<Icon name={f.icon} size={18} />
					</span>
					<h3 class="relative mt-4 text-[16px] font-semibold">{f.title}</h3>
					<p class="relative mt-1.5 max-w-md text-sm leading-relaxed text-muted">{f.body}</p>

					{#if f.visual === 'server'}
						<div class="relative mt-6 grid gap-2 sm:grid-cols-2" aria-hidden="true">
							<div class="rounded-lg border border-border bg-bg p-3 text-xs">
								<div class="flex items-center gap-2 font-medium"><Icon name="globe" size={13} class="text-subtle" /> In the browser</div>
								<p class="mt-1 text-subtle">No server, just your key</p>
							</div>
							<div class="rounded-lg border border-border bg-bg p-3 text-xs">
								<div class="flex items-center justify-between gap-2 font-medium">
									<span class="flex items-center gap-2"><Icon name="server" size={13} class="text-subtle" /> my-vps</span>
									<span class="flex items-center gap-1.5 font-normal text-subtle"><Dot state="done" size={6} /> Online</span>
								</div>
								<p class="mt-1 text-subtle">Working 24/7</p>
							</div>
						</div>
					{:else if f.visual === 'agents'}
						<ul class="relative mt-6 space-y-2" aria-hidden="true">
							{#each agents as a (a.name)}
								<li class="flex items-center gap-3 rounded-lg border border-border bg-bg px-3 py-2 text-xs">
									<Dot state={a.state} size={7} />
									<span class="w-20 shrink-0 font-medium">{a.name}</span>
									<span class="truncate text-subtle {a.state === 'running' ? 'shimmer' : ''}">{a.step}</span>
								</li>
							{/each}
						</ul>
					{:else if f.visual === 'pools'}
						<div class="relative mt-6 rounded-lg border border-border bg-bg p-3 text-xs" aria-hidden="true">
							<div class="mb-2.5 flex items-center justify-between text-subtle">
								<span class="font-mono">pool: fast</span><span>3 keys</span>
							</div>
							<div class="flex h-2 overflow-hidden rounded-full bg-raised">
								{#each pool as p, j (p.model)}
									<span class="bar h-full" style="width:{p.share}%;opacity:{1 - j * 0.28}"></span>
								{/each}
							</div>
							<div class="mt-2 flex gap-4 text-subtle">
								{#each pool as p (p.model)}<span>{p.model} {p.share}%</span>{/each}
							</div>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	</div>
</section>

<style>
	.tile {
		transition:
			border-color var(--dur) var(--ease),
			transform 240ms var(--ease);
		animation: tile-in 520ms var(--ease) both;
		animation-delay: var(--d);
	}
	.tile:hover {
		border-color: var(--border-strong);
		transform: translateY(-2px);
	}
	.tile-glow {
		background: radial-gradient(420px circle at 0% 0%, var(--accent-soft), transparent 60%);
		opacity: 0;
		transition: opacity 300ms var(--ease);
	}
	.tile:hover .tile-glow {
		opacity: 1;
	}
	.icon {
		background-image: radial-gradient(closest-side, var(--accent-soft), transparent);
	}
	.bar {
		background: var(--accent);
	}
	.bar + .bar {
		border-left: 2px solid var(--bg);
	}
	@keyframes tile-in {
		from {
			opacity: 0;
			transform: translateY(10px);
		}
		to {
			opacity: 1;
			transform: none;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.tile,
		.tile-glow {
			animation: none;
			transition: none;
		}
		.tile:hover {
			transform: none;
		}
	}
</style>
