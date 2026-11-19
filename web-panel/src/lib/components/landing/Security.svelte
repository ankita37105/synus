<script lang="ts">
	import Icon from '$lib/components/Icon.svelte';

	const points = [
		{
			icon: 'lock',
			title: 'A sealed vault',
			body: 'Saved logins are encrypted in your browser, and only your own servers can unlock them. Synus can’t read them. The agent can sign in with a login, but never sees the password.'
		},
		{
			icon: 'key',
			title: 'Keys encrypted, your choice where',
			body: 'Keep a model key encrypted on Synus, unlocked in memory only to run your requests. Or lock it to your server, so only that server can unlock it.'
		},
		{
			icon: 'shield',
			title: 'Approvals before risky steps',
			body: 'Before a risky command or a system change, a card shows exactly what will run. Approve or deny. If nobody answers, the answer is no.'
		},
		{
			icon: 'server',
			title: 'A machine you control',
			body: 'On a VPS, your agent runs on your own server. It never gets full control: system changes go through a short, fixed list of allowed actions.'
		}
	] as const;
</script>

<section id="security" class="sec relative isolate overflow-hidden" aria-labelledby="security-title">
	<div class="sec-bg pointer-events-none absolute inset-0 -z-10" aria-hidden="true"></div>

	<div class="mx-auto grid w-full max-w-5xl gap-14 px-6 py-24 sm:py-28 lg:grid-cols-[1fr_1.05fr] lg:items-center">
		<div>
			<p class="eyebrow">Security</p>
			<h2 id="security-title" class="mt-3 text-[clamp(28px,4.2vw,40px)] font-semibold leading-[1.1] tracking-tighter">
				Your server.<br /><span class="text-muted">Your keys.</span>
			</h2>
			<p class="mt-5 max-w-md text-[16px] leading-relaxed text-muted">
				Synus is built so you stay in charge: secrets are sealed, risky work waits for you, and the
				agent lives on a machine you control.
			</p>
			<div class="mt-8 flex flex-wrap gap-x-6 gap-y-3 text-label">
				<a href="/security" class="sec-link inline-flex items-center gap-1.5 text-fg">
					How we keep it safe <Icon name="chevron-right" size={14} />
				</a>
				<a href="/what-synus-does" class="sec-link inline-flex items-center gap-1.5 text-muted hover:text-fg">
					What Synus does <Icon name="chevron-right" size={14} />
				</a>
			</div>

			<!-- illustrative approval card -->
			<div class="sec-card mt-12 max-w-md rounded-xl border border-border bg-surface p-4 shadow-pop" aria-hidden="true">
				<div class="flex items-center gap-2 text-xs text-subtle">
					<span class="sec-pulse h-1.5 w-1.5 rounded-full bg-waiting"></span>
					System change · waiting for you
				</div>
				<p class="mt-2.5 text-label">Install nginx on web-1</p>
				<code class="mt-2 block truncate rounded-md bg-raised px-3 py-2 font-mono text-xs text-muted">apt-get install -y nginx</code>
				<div class="mt-3.5 flex gap-2">
					<span class="inline-flex h-7 items-center rounded-full bg-inverse px-3 text-sm font-medium text-on-inverse">Approve</span>
					<span class="inline-flex h-7 items-center rounded-full border border-border px-3 text-sm text-muted">Deny</span>
				</div>
			</div>
		</div>

		<div class="relative">
			<svg
				class="sec-mark pointer-events-none absolute -right-6 -top-10 h-40 w-40 text-border-strong"
				viewBox="0 0 160 160"
				fill="none"
				aria-hidden="true"
			>
				<circle cx="80" cy="80" r="70" stroke="currentColor" stroke-dasharray="2 6" />
				<circle cx="80" cy="80" r="48" stroke="currentColor" />
				<rect x="62" y="74" width="36" height="28" rx="6" stroke="currentColor" stroke-width="1.5" />
				<path d="M69 74v-7a11 11 0 0 1 22 0v7" stroke="currentColor" stroke-width="1.5" />
				<circle cx="80" cy="88" r="3" fill="var(--accent)" />
			</svg>

			<ul class="relative grid gap-3 sm:grid-cols-2">
				{#each points as p (p.title)}
					<li class="sec-item rounded-xl border border-border bg-surface p-5">
						<span class="flex h-9 w-9 items-center justify-center rounded-full border border-border text-muted">
							<Icon name={p.icon} size={17} />
						</span>
						<h3 class="mt-4 text-label">{p.title}</h3>
						<p class="mt-1.5 text-sm leading-relaxed text-muted">{p.body}</p>
					</li>
				{/each}
			</ul>
		</div>
	</div>
</section>

<style>
	.sec-bg {
		background:
			radial-gradient(60% 50% at 85% 30%, var(--accent-soft), transparent 70%),
			linear-gradient(to bottom, transparent, var(--surface) 50%, transparent);
		opacity: 0.6;
	}
	.sec-item {
		transition:
			border-color var(--dur) var(--ease),
			transform var(--dur) var(--ease);
	}
	.sec-item:hover {
		border-color: var(--border-strong);
		transform: translateY(-2px);
	}
	.sec-link :global(svg) {
		transition: transform var(--dur) var(--ease);
	}
	.sec-link:hover :global(svg) {
		transform: translateX(2px);
	}
	.sec-pulse {
		animation: pulse-dot 1.6s ease-in-out infinite;
	}
	.sec-mark {
		opacity: 0.7;
	}
	@media (prefers-reduced-motion: reduce) {
		.sec-item,
		.sec-link :global(svg) {
			transition: none;
		}
		.sec-item:hover {
			transform: none;
		}
		.sec-pulse {
			animation: none;
		}
	}
</style>
