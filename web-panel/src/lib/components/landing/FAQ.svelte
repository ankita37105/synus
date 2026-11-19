<script lang="ts">
	import Icon from '$lib/components/Icon.svelte';

	type QA = { q: string; a: string; link?: { href: string; label: string } };

	const items: QA[] = [
		{
			q: 'Do I need a server?',
			a: 'No. Add your own model key, set it to “Use on Synus”, and start chatting in the browser. Connect a Linux VPS (Ubuntu or Debian) when you want the agent to work on your own machine around the clock, run scheduled jobs and keep project files there.'
		},
		{
			q: 'Which models can I use?',
			a: 'Your own keys from OpenAI, Anthropic, OpenRouter, Google, xAI, Groq, DeepSeek, Mistral, Together, Fireworks or Ollama, or any OpenAI-compatible service. With Auto model, Synus picks a fast or a strong model from your keys for each message, and can spread work across them.'
		},
		{
			q: 'Is it free?',
			a: 'Yes. Synus is free. You bring your own model key and pay your provider for what you use. If you connect a server, you pay your hosting provider for it.'
		},
		{
			q: 'Can Synus see my passwords?',
			a: 'No. Saved logins are encrypted in your browser, and only your own servers can unlock them. The agent can sign in with a saved login, but it never sees the password. Model keys can also be locked to your server, so Synus only passes along a copy it cannot read.'
		},
		{
			q: 'What happens when I close the tab?',
			a: 'The work keeps going. Tasks run on Synus or on your server, not in your browser. Open Synus again later to see the result. If a step needs your approval, the card waits in the chat for you.'
		},
		{
			q: 'Will it do risky things without asking?',
			a: 'Before a risky command or a system change, it shows a card with exactly what will run, and waits for you to approve or deny. If nobody answers in time, the answer is no.'
		},
		{
			q: 'Can I watch and control subagents?',
			a: 'Yes. When a task on your server splits into several subagents working in parallel, each one shows up live with its current step. You can message one to steer it, or stop it.'
		},
		{
			q: 'How do updates reach my server?',
			a: 'Connected servers update themselves when a new version is out, and never in the middle of a task. You can switch this off in Settings > Servers and update by hand instead.'
		},
		{
			q: 'What is the agent built on?',
			a: 'The agent that runs on your server is a fork of Hermes Agent, an open-source agent (MIT licence), plus the Synus pieces that connect it to your chats, vault and approvals.'
		},
		{
			q: 'How do I delete my data?',
			a: 'You can delete chats, files, keys, saved logins and servers one by one, or delete your whole account in Settings → Advanced. Deleting your account removes your chats, files, servers and stored keys from Synus and uninstalls the agent from servers that are online. Files the agent created on your servers stay there.',
			link: { href: '/data-retention', label: 'Read the data retention policy' }
		}
	];

	let open = $state<number | null>(0);
	const uid = $props.id();
</script>

<section id="faq" class="faq relative isolate" aria-labelledby="{uid}-title">
	<div class="mx-auto grid w-full max-w-5xl gap-12 px-6 py-24 sm:py-28 lg:grid-cols-[0.8fr_1.2fr]">
		<div>
			<p class="eyebrow">FAQ</p>
			<h2 id="{uid}-title" class="mt-3 text-[clamp(28px,4.2vw,40px)] font-semibold leading-[1.1] tracking-tighter">
				Questions,<br /><span class="text-muted">answered plainly.</span>
			</h2>
			<p class="mt-5 max-w-sm text-[16px] leading-relaxed text-muted">
				Still unsure about something? The help guides go into detail on keys, servers, logins and
				connectors.
			</p>
		</div>

		<ul class="divide-y divide-border border-y border-border">
			{#each items as item, i (item.q)}
				{@const expanded = open === i}
				<li>
					<h3>
						<button
							type="button"
							id="{uid}-q{i}"
							class="faq-q flex w-full items-center justify-between gap-6 py-5 text-left text-base font-medium"
							aria-expanded={expanded}
							aria-controls="{uid}-a{i}"
							onclick={() => (open = expanded ? null : i)}
						>
							<span>{item.q}</span>
							<span
								class="faq-icon flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-border text-muted"
								class:faq-open={expanded}
								aria-hidden="true"
							>
								<Icon name="chevron-down" size={14} />
							</span>
						</button>
					</h3>
					<div
						id="{uid}-a{i}"
						role="region"
						aria-labelledby="{uid}-q{i}"
						class="faq-a grid"
						class:faq-a-open={expanded}
						inert={!expanded}
					>
						<div class="overflow-hidden">
							<p class="max-w-xl pb-5 pr-12 text-[15px] leading-relaxed text-muted">
								{item.a}
								{#if item.link}
									<a href={item.link.href} class="ml-1 whitespace-nowrap text-fg underline decoration-border-strong underline-offset-4 hover:decoration-current">{item.link.label}</a>
								{/if}
							</p>
						</div>
					</div>
				</li>
			{/each}
		</ul>
	</div>
</section>

<style>
	.faq-q {
		color: var(--text);
		transition: color var(--dur) var(--ease);
	}
	.faq-q:hover .faq-icon {
		border-color: var(--border-strong);
		color: var(--text);
	}
	.faq-q:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: 4px;
		border-radius: 6px;
	}
	.faq-icon {
		transition:
			transform var(--dur) var(--ease),
			border-color var(--dur) var(--ease),
			color var(--dur) var(--ease);
	}
	.faq-open {
		transform: rotate(180deg);
		color: var(--text);
	}
	.faq-a {
		grid-template-rows: 0fr;
		transition: grid-template-rows var(--dur) var(--ease);
	}
	.faq-a-open {
		grid-template-rows: 1fr;
	}
	@media (prefers-reduced-motion: reduce) {
		.faq-q,
		.faq-icon,
		.faq-a {
			transition: none;
		}
	}
</style>
