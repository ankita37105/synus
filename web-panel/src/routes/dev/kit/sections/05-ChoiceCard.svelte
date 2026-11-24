<script lang="ts">
	// Kit: ChoiceCard (v2 choice / approval card). Sample data only, nothing is sent.
	import ChoiceCard from '$lib/components/cards/ChoiceCard.svelte';
	import type { ChoiceOption } from '$lib/bots/types';

	const wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
	let log = $state<string[]>([]);
	const note = (s: string): void => {
		log = [s, ...log].slice(0, 6);
	};
	const pickLog = (name: string) => (value: string, text?: string) => note(`${name}: ${value}${text ? ` "${text}"` : ''}`);
	const slowPick = (name: string) => async (value: string, text?: string) => {
		await wait(1200);
		note(`${name}: ${value}${text ? ` "${text}"` : ''}`);
	};
	let failNext = $state(true);
	const flakyPick = async (value: string) => {
		await wait(700);
		if (failNext) {
			failNext = false;
			throw new Error('The hub did not answer. Nothing was sent.');
		}
		note(`flaky: ${value}`);
	};

	const lilet: ChoiceOption[] = [
		{ value: 'send', label: 'Send reply' },
		{ value: 'hold', label: 'Hold off' },
		{ value: 'dm', label: 'Also DM the seller' }
	];
	const writes: ChoiceOption[] = [
		{ value: 'approve', label: 'Approve', hint: 'Recommended' },
		{ value: 'hold', label: 'Hold' }
	];
	const shell: ChoiceOption[] = [
		{ value: 'once', label: 'Allow once' },
		{ value: 'session', label: 'Allow for this chat' },
		{ value: 'always', label: 'Always allow', hint: 'Skips this question next time' },
		{ value: 'deny', label: 'Deny', tone: 'danger' }
	];
	const repo: ChoiceOption[] = [
		{ value: 'web', label: 'synus/web-panel' },
		{ value: 'hub', label: 'synus/hub' }
	];
	const routine: ChoiceOption[] = [
		{ value: 'on', label: 'Turn it on', hint: 'Weekdays at 9:00 AM' },
		{ value: 'test', label: 'Test run first' },
		{ value: 'no', label: 'Not now' }
	];

	const writeList = [
		'1. Update 3 product prices in Shopify',
		'2. Post a reply in #support',
		'3. Create calendar event "Supplier call" Thu 2:00 PM',
		'4. Archive 12 read newsletters'
	].join('\n');
	const shellCmd = `sudo rm -rf /var/www/old-site && \\
  git -C /srv/app fetch --all && \\
  git -C /srv/app reset --hard origin/main && \\
  systemctl restart app.service`;

	let dismissed = $state(false);
	let liletPicked = $state<string | undefined>();
</script>

<div class="grid gap-8 lg:grid-cols-[1fr_auto]">
	<div class="flex max-w-col flex-col gap-4">
		<p class="meta">Live examples: click a row or focus a card and press a letter. Nothing is sent.</p>

		{#if !dismissed}
			<ChoiceCard
				title="Want me to send that to Lilet?"
				subtitle="I won't send anything until you pick."
				options={lilet}
				bind:picked={liletPicked}
				onpick={pickLog('lilet')}
				undoable={6}
				dismissible
				ondismiss={() => {
					dismissed = true;
					note('lilet: dismissed');
				}}
			/>
		{:else}
			<button class="chip self-start" type="button" onclick={() => (dismissed = false)}>Show the dismissed card again</button>
		{/if}

		<ChoiceCard
			title="Approve these write actions?"
			subtitle="Four changes across Shopify, Slack and Calendar."
			options={writes}
			badge={{ tone: 'warn', label: 'Acts for you' }}
			detail={writeList}
			detailLabel="Actions to approve"
			onpick={slowPick('writes')}
		/>

		<ChoiceCard
			title="Run this on first vps?"
			subtitle="Cleans the old site and resets the app to main."
			options={shell}
			badge={{ tone: 'err', label: 'Deletes data' }}
			detail={shellCmd}
			detailLabel="Command"
			onpick={slowPick('shell')}
			dismissible
		/>

		<ChoiceCard
			title="Which repo should I open the PR on?"
			options={repo}
			allowText
			textPlaceholder="Something else…"
			onpick={pickLog('repo')}
		/>

		<ChoiceCard
			title="Enable routine “Overnight perk PRs”?"
			subtitle="Every weekday morning I'll open PRs for new perks and post a summary here."
			options={routine}
			badge={{ tone: 'ok', label: 'Read only' }}
			onpick={pickLog('routine')}
		/>

		<h3 class="mt-4 text-label text-muted">States</h3>
		<ChoiceCard title="Want me to send that to Lilet?" options={lilet} picked="send" state="done" onpick={() => {}} />
		<ChoiceCard title="Which repo?" options={repo} picked="text" pickedText="the docs site repo" state="done" onpick={() => {}} />
		<ChoiceCard title="Approve these write actions?" options={writes} picked="approve" state="pending" onpick={() => {}} />
		<ChoiceCard title="Deploy the preview build?" options={writes} state="expired" onpick={() => {}} />
		<ChoiceCard
			title="Run this on first vps?"
			options={shell}
			picked="once"
			state="error"
			error="The hub did not answer. Nothing was run."
			onpick={() => {}}
		/>
		<ChoiceCard
			title="Retry demo: the first pick fails"
			subtitle="Pick anything, then press Try again."
			options={writes}
			onpick={flakyPick}
		/>

		<div class="rounded-card border border-border px-3 py-2" aria-live="off">
			<p class="meta">Picks (latest first)</p>
			{#each log as l, i (i)}
				<p class="font-mono text-meta text-fg-2">{l}</p>
			{:else}
				<p class="text-meta text-subtle">None yet</p>
			{/each}
		</div>
	</div>

	<div class="flex flex-col gap-3">
		<p class="meta">375px, compact</p>
		<div class="flex w-[375px] max-w-full flex-col gap-3 rounded-island border border-border bg-bg p-3">
			<ChoiceCard
				compact
				title="Want me to send that to Lilet?"
				subtitle="I won't send anything until you pick."
				options={lilet}
				onpick={pickLog('narrow')}
				undoable
				dismissible
			/>
			<ChoiceCard
				compact
				title="Run this on first vps?"
				options={shell}
				badge={{ tone: 'err', label: 'Deletes data' }}
				detail={shellCmd}
				onpick={slowPick('narrow shell')}
			/>
			<ChoiceCard compact title="Which repo?" options={repo} allowText onpick={pickLog('narrow repo')} />
			<ChoiceCard compact title="Approve these write actions?" options={writes} picked="approve" state="done" onpick={() => {}} />
		</div>
	</div>
</div>
