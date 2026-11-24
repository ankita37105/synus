<script lang="ts">
	import Icon from '$lib/components/Icon.svelte';
	import Dot from '$lib/components/Dot.svelte';
</script>

<section id="how" class="relative scroll-mt-20" aria-labelledby="how-title">
	<div class="mx-auto w-full max-w-5xl px-6 py-24">
		<div class="mx-auto max-w-2xl text-center">
			<p class="eyebrow">How it works</p>
			<h2 id="how-title" class="mt-3 text-[clamp(26px,4vw,36px)] font-semibold leading-tight tracking-tight">
				From key to working agent in minutes
			</h2>
			<p class="mt-4 text-[16px] leading-relaxed text-muted">
				No server needed to start. Add one later when you want maya to keep working while you are
				away.
			</p>
		</div>

		<ol class="steps relative mt-16 grid gap-5 md:grid-cols-3">
			<!-- connecting line behind the step numbers (desktop) -->
			<span class="steps-line pointer-events-none absolute left-[16.6%] right-[16.6%] top-[27px] hidden h-px md:block" aria-hidden="true"></span>

			<!-- 1. model key -->
			<li class="step relative flex flex-col rounded-xl border border-border bg-surface p-6" style="--d:0ms">
				<span class="num relative z-sticky flex h-[54px] w-[54px] items-center justify-center self-center rounded-full border border-border bg-bg text-accent md:self-start">
					<Icon name="key" size={20} />
				</span>
				<p class="mt-5 text-xs font-medium uppercase tracking-wide text-subtle">Step 1</p>
				<h3 class="mt-1 text-[17px] font-semibold">Add a model key</h3>
				<p class="mt-2 text-sm leading-relaxed text-muted">
					Synus is free. Paste a key from OpenAI, Anthropic, OpenRouter or Google. It is stored
					encrypted and never shown again.
				</p>
				<div class="mt-5 rounded-lg border border-border bg-bg px-3 py-2.5 font-mono text-xs text-muted" aria-hidden="true">
					<div class="flex items-center justify-between gap-2">
						<span>sk-••••••••••••3f9a</span>
						<span class="flex items-center gap-1.5 text-done"><Icon name="check" size={13} /> Works</span>
					</div>
				</div>
			</li>

			<!-- 2. optional server -->
			<li class="step relative flex flex-col rounded-xl border border-border bg-surface p-6" style="--d:90ms">
				<span class="num relative z-sticky flex h-[54px] w-[54px] items-center justify-center self-center rounded-full border border-border bg-bg text-accent md:self-start">
					<Icon name="server" size={20} />
				</span>
				<p class="mt-5 text-xs font-medium uppercase tracking-wide text-subtle">
					Step 2 <span class="ml-1 rounded-full border border-border px-1.5 py-px normal-case tracking-normal">optional</span>
				</p>
				<h3 class="mt-1 text-[17px] font-semibold">Connect your server</h3>
				<p class="mt-2 text-sm leading-relaxed text-muted">
					Run one command on your Ubuntu or Debian VPS. No login shared with Synus. Your agent then
					works there around the clock.
				</p>
				<div class="mt-5 rounded-lg border border-border bg-bg px-3 py-2.5 font-mono text-xs" aria-hidden="true">
					<div class="flex items-center gap-2 truncate text-muted">
						<span class="text-accent">$</span><span class="truncate">curl -fsSL …/install.sh | bash -s …</span>
					</div>
					<div class="mt-1.5 flex items-center gap-2 text-subtle"><Dot state="done" size={6} /> Online</div>
				</div>
			</li>

			<!-- 3. tell maya -->
			<li class="step relative flex flex-col rounded-xl border border-border bg-surface p-6" style="--d:180ms">
				<span class="num relative z-sticky flex h-[54px] w-[54px] items-center justify-center self-center rounded-full border border-border bg-bg text-accent md:self-start">
					<Icon name="chat" size={20} />
				</span>
				<p class="mt-5 text-xs font-medium uppercase tracking-wide text-subtle">Step 3</p>
				<h3 class="mt-1 text-[17px] font-semibold">Tell maya what to do</h3>
				<p class="mt-2 text-sm leading-relaxed text-muted">
					Describe the job in plain words. Watch each step live, approve risky actions, and steer
					or stop at any time.
				</p>
				<div class="mt-5 space-y-1.5 rounded-lg border border-border bg-bg px-3 py-2.5 text-xs" aria-hidden="true">
					<div class="flex items-center gap-2 text-muted"><Icon name="check" size={12} class="text-subtle" /> Read the repo</div>
					<div class="flex items-center gap-2"><Dot state="running" size={6} /> <span class="shimmer">Deploying the app</span></div>
				</div>
			</li>
		</ol>
	</div>
</section>

<style>
	.steps-line {
		background: linear-gradient(90deg, transparent, var(--border-strong) 15%, var(--border-strong) 85%, transparent);
	}
	.step {
		transition:
			border-color var(--dur) var(--ease),
			transform 240ms var(--ease);
		animation: step-in 520ms var(--ease) both;
		animation-delay: var(--d);
	}
	.step:hover {
		border-color: var(--border-strong);
		transform: translateY(-2px);
	}
	.num {
		box-shadow: 0 0 0 6px var(--bg);
		background-image: radial-gradient(closest-side, var(--accent-soft), transparent);
	}
	@keyframes step-in {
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
		.step {
			animation: none;
			transition: none;
		}
		.step:hover {
			transform: none;
		}
	}
</style>
