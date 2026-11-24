<script lang="ts">
	// "New bot" interview: looks like a chat with the default bot. It asks what the bot should do, when it works,
	// which apps it uses and what it is called, then shows a proposal as a ChoiceCard (Create / Edit / Cancel).
	// Create installs a template with source "chat". Standalone: mount it on a page or inside the default bot's DM.
	import { onMount, tick } from 'svelte';
	import { connectorsApi } from '$lib/api';
	import { templatesApi, type BotView, type InstallResult, type Manifest } from '$lib/api/templates';
	import type { BotLook, BotShape, ChoiceOption } from '$lib/bots/types';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Input from '$lib/components/Input.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Textarea from '$lib/components/Textarea.svelte';
	import ChoiceCard from '$lib/components/cards/ChoiceCard.svelte';
	import { APP_SUGGESTIONS, WHEN_OPTIONS, parseApps, proposalDetail, suggestName, toProposeBody, whenText } from './interview';
	import { prettyConnector } from './templates';

	interface Props {
		/** the bot that asks the questions (default: the user's agent) */
		botName?: string;
		botLook?: BotLook;
		/** a bot was created from the proposal */
		oncreated?: (bot: BotView, result: InstallResult) => void;
		/** the user cancelled the proposal */
		oncancel?: () => void;
		class?: string;
	}
	let { botName, botLook, oncreated, oncancel, class: cls = '' }: Props = $props();

	const asker = $derived(botName ?? app.agentName);
	const askerLook = $derived<BotLook>(botLook ?? { shape: app.agent.avatar.shape, color: 1 });

	type Step = 'job' | 'when' | 'apps' | 'name' | 'propose' | 'review' | 'edit' | 'done' | 'cancelled';
	type Item =
		| { id: number; kind: 'bot' | 'user' | 'system'; text: string }
		| { id: number; kind: 'when' }
		| { id: number; kind: 'apps' }
		| { id: number; kind: 'proposal'; manifest: Manifest }
		| { id: number; kind: 'created'; result: InstallResult };

	let items = $state<Item[]>([]);
	let step = $state<Step>('job');
	let uid = 0;
	let jobText = $state('');
	let nameText = $state('');
	let busy = $state(false);
	let names = $state<Record<string, string>>({});
	let answers = { job: '', when: '', apps: [] as string[], name: '' };
	let draft = $state<Manifest | null>(null);
	let end = $state<HTMLElement | null>(null);

	const SHAPES: BotShape[] = ['orb', 'square', 'blob', 'spark', 'diamond', 'hex', 'petal', 'ring'];
	const COLORS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] as const;

	function say(kind: 'bot' | 'user' | 'system', text: string) {
		items.push({ id: ++uid, kind, text });
	}
	function start() {
		items = [];
		answers = { job: '', when: '', apps: [], name: '' };
		jobText = '';
		nameText = '';
		draft = null;
		busy = false;
		step = 'job';
		say('bot', 'What should the new bot do? Describe its job in a sentence or two.');
	}
	onMount(() => {
		start();
		void connectorsApi
			.catalog()
			.then((c) => (names = Object.fromEntries(c.map((x) => [x.id, x.name]))))
			.catch(() => {});
	});

	$effect(() => {
		void items.length;
		void step;
		void tick().then(() => end?.scrollIntoView?.({ block: 'nearest' }));
	});

	function sendJob(e: Event) {
		e.preventDefault();
		const t = jobText.trim();
		if (!t) return;
		answers.job = t;
		say('user', t);
		jobText = '';
		say('bot', 'When should it work?');
		items.push({ id: ++uid, kind: 'when' });
		step = 'when';
	}

	function pickWhen(value: string) {
		answers.when = whenText(value);
		say('bot', 'Which apps should it use?');
		items.push({ id: ++uid, kind: 'apps' });
		step = 'apps';
	}

	function pickApps(value: string, text?: string) {
		answers.apps = value === 'none' ? [] : value === 'text' ? parseApps(text ?? '') : [value];
		nameText = suggestName(answers.job);
		say('bot', 'What should I call it? You can change my suggestion.');
		step = 'name';
	}

	async function sendName(e: Event) {
		e.preventDefault();
		const n = nameText.trim();
		if (!n || busy) return;
		answers.name = n.slice(0, 40);
		say('user', answers.name);
		step = 'propose';
		busy = true;
		try {
			const p = await templatesApi.propose(toProposeBody(answers));
			items.push({ id: ++uid, kind: 'bot', text: 'Here is what I would create.' });
			items.push({ id: ++uid, kind: 'proposal', manifest: p.manifest });
			step = 'review';
		} catch (err) {
			say('system', `I could not put that together: ${err instanceof Error ? err.message : 'something went wrong'}. Try again.`);
			step = 'name';
		} finally {
			busy = false;
		}
	}

	const connectorNames = (m: Manifest) => (m.connectors ?? []).map((id) => names[id] ?? prettyConnector(id));

	async function pickProposal(m: Manifest, value: string) {
		if (value === 'create') {
			const r = await templatesApi.install({ manifest: m, source: 'chat' }); // a rejection shows on the card, with retry
			items.push({ id: ++uid, kind: 'created', result: r });
			step = 'done';
			oncreated?.(r.bot, r);
		} else if (value === 'edit') {
			draft = JSON.parse(JSON.stringify(m)) as Manifest;
			step = 'edit';
		} else {
			say('system', 'Cancelled. Nothing was created.');
			step = 'cancelled';
			oncancel?.();
		}
	}

	function saveEdit(e: Event) {
		e.preventDefault();
		if (!draft || !draft.name.trim() || !draft.instructions.trim()) return;
		const m: Manifest = { ...draft, name: draft.name.trim().slice(0, 40), instructions: draft.instructions.trim() };
		if (!m.label?.trim()) delete m.label;
		draft = null;
		say('user', `Edited: ${m.name}`);
		items.push({ id: ++uid, kind: 'proposal', manifest: m });
		step = 'review';
	}

	const proposalOptions: ChoiceOption[] = [
		{ value: 'create', label: 'Create it', hint: 'Routines start turned off' },
		{ value: 'edit', label: 'Edit first' },
		{ value: 'cancel', label: 'Cancel', tone: 'danger' }
	];
	const appOptions: ChoiceOption[] = [
		...APP_SUGGESTIONS,
		{ value: 'none', label: 'None' }
	];
</script>

{#snippet avatarLine(text: string, testRole: string)}
	<div class="rise flex items-start gap-3" data-testid="interview-msg" data-role={testRole}>
		<BotAvatar look={askerLook} size="sm" />
		<p class="min-w-0 max-w-[85%] break-words pt-1 text-base leading-relaxed text-fg">{text}</p>
	</div>
{/snippet}

<section class="flex flex-col gap-4 {cls}" aria-label="New bot" data-testid="interview" data-step={step}>
	<header class="flex items-center gap-3">
		<BotAvatar look={askerLook} size="md" />
		<div class="min-w-0">
			<h2 class="text-label">{asker}</h2>
			<p class="text-meta text-subtle">Setting up a new bot with you</p>
		</div>
	</header>

	<div class="flex flex-col gap-4" aria-live="polite">
		{#each items as it (it.id)}
			{#if it.kind === 'bot'}
				{@render avatarLine(it.text, 'bot')}
			{:else if it.kind === 'user'}
				<div class="rise flex justify-end" data-testid="interview-msg" data-role="user">
					<p class="max-w-[80%] whitespace-pre-wrap break-words rounded-island rounded-br-md bg-surface px-4 py-2.5 text-base leading-relaxed text-fg">{it.text}</p>
				</div>
			{:else if it.kind === 'system'}
				<p class="rise text-center text-meta text-subtle" data-testid="interview-msg" data-role="system">{it.text}</p>
			{:else if it.kind === 'when'}
				<div class="pl-10" data-testid="interview-when">
					<ChoiceCard title="When should it work?" options={WHEN_OPTIONS} onpick={(v) => pickWhen(v)} />
				</div>
			{:else if it.kind === 'apps'}
				<div class="pl-10" data-testid="interview-apps">
					<ChoiceCard
						title="Which apps should it use?"
						subtitle="You connect them afterwards. Nothing is shared yet."
						options={appOptions}
						allowText
						textPlaceholder="Other apps, separated by commas"
						onpick={(v, t) => pickApps(v, t)}
					/>
				</div>
			{:else if it.kind === 'proposal'}
				<div class="pl-10" data-testid="interview-proposal" data-name={it.manifest.name}>
					<ChoiceCard
						title="Create “{it.manifest.name}”?"
						subtitle="Nothing is created until you pick Create."
						options={proposalOptions}
						detail={proposalDetail(it.manifest, connectorNames(it.manifest))}
						detailLabel="Proposed bot"
						onpick={(v) => pickProposal(it.manifest, v)}
					/>
				</div>
			{:else if it.kind === 'created'}
				{@const r = it.result}
				<div class="rise flex items-start gap-3 rounded-card border border-border bg-surface p-4" data-testid="interview-created" data-bot-id={r.bot.id}>
					<BotAvatar look={r.bot.look} size="md" />
					<div class="min-w-0 flex-1">
						<p class="flex items-center gap-1.5 text-label"><Icon name="check" size={15} class="text-done" /><span data-testid="interview-created-line">Created {r.bot.name}</span></p>
						<p class="mt-0.5 text-sm text-muted">
							{r.routines.length ? `${r.routines.length} ${r.routines.length === 1 ? 'routine' : 'routines'}, all turned off.` : 'No routines; it works when you ask.'}
							{#if r.missing_connectors.length}
								Connect {r.missing_connectors.map((c) => c.name).join(', ')} to finish.
							{/if}
						</p>
						{#if r.missing_connectors.length}
							<div class="mt-2"><Button size="sm" variant="secondary" href="/settings/connectors"><Icon name="plug" size={14} />Connect</Button></div>
						{/if}
					</div>
				</div>
			{/if}
		{/each}
		{#if step === 'propose'}
			<div class="flex items-center gap-2 pl-10 text-sm text-muted" role="status" data-testid="interview-working"><Spinner size={14} />Putting it together…</div>
		{/if}
		<div bind:this={end}></div>
	</div>

	{#if step === 'job'}
		<form class="flex flex-col gap-2" onsubmit={sendJob} data-testid="interview-job-form">
			<label class="sr-only" for="interview-job">What should the new bot do?</label>
			<textarea
				id="interview-job"
				bind:value={jobText}
				rows="3"
				placeholder="For example: read my GitHub releases and tell me if anything breaks"
				class="pressable w-full resize-y rounded-ctl border border-input-border bg-transparent px-3 py-2.5 text-base text-fg placeholder:text-subtle hover:border-input-border-hover focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft"
				data-testid="interview-input"
				onkeydown={(e) => {
					if (e.key === 'Enter' && !e.shiftKey) sendJob(e);
				}}
			></textarea>
			<div class="flex justify-end">
				<span data-testid="interview-send" class="contents"><Button type="submit" variant="primary" size="sm" disabled={!jobText.trim()}>Next</Button></span>
			</div>
		</form>
	{:else if step === 'name'}
		<form class="flex items-end gap-2" onsubmit={sendName} data-testid="interview-name-form">
			<div class="min-w-0 flex-1">
				<label class="label mb-1.5 block" for="interview-name">Name</label>
				<input
					id="interview-name"
					bind:value={nameText}
					maxlength="40"
					autocomplete="off"
					class="pressable h-10 w-full rounded-ctl border border-input-border bg-transparent px-3 text-[16px] text-fg hover:border-input-border-hover focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-base"
					data-testid="interview-name"
				/>
			</div>
			<span data-testid="interview-name-next" class="contents"><Button type="submit" variant="primary" disabled={!nameText.trim() || busy}>Continue</Button></span>
		</form>
	{:else if step === 'edit' && draft}
		<form class="flex flex-col gap-3 rounded-card border border-border bg-surface p-4" onsubmit={saveEdit} data-testid="interview-edit-form">
			<h3 class="text-label">Edit the proposal</h3>
			<Input label="Name" bind:value={draft.name} />
			<Input label="Label" hint="A short role shown next to the name, optional." value={draft.label ?? ''} oninput={(e) => draft && (draft.label = (e.currentTarget as HTMLInputElement).value.slice(0, 24))} />
			<Textarea label="Instructions" rows={8} bind:value={draft.instructions} />
			<div class="flex flex-wrap items-end gap-3">
				<div class="flex flex-col gap-1.5">
					<label class="label" for="interview-shape">Shape</label>
					<select id="interview-shape" bind:value={draft.look.shape} class="h-10 rounded-ctl border border-input-border bg-transparent px-3 text-base text-fg">
						{#each SHAPES as s (s)}<option value={s}>{s}</option>{/each}
					</select>
				</div>
				<div class="flex flex-col gap-1.5">
					<label class="label" for="interview-color">Colour</label>
					<select id="interview-color" bind:value={draft.look.color} class="h-10 rounded-ctl border border-input-border bg-transparent px-3 text-base text-fg">
						{#each COLORS as c (c)}<option value={c}>{c}</option>{/each}
					</select>
				</div>
				<BotAvatar look={draft.look} size="md" />
			</div>
			<div class="flex justify-end gap-2">
				<Button variant="ghost" onclick={() => {
					draft = null;
					say('system', 'Cancelled. Nothing was created.');
					step = 'cancelled';
					oncancel?.();
				}}>Cancel</Button>
				<span data-testid="interview-edit-save" class="contents"><Button type="submit" variant="primary" disabled={!draft.name.trim() || !draft.instructions.trim()}>Back to proposal</Button></span>
			</div>
		</form>
	{:else if step === 'cancelled' || step === 'done'}
		<div class="flex justify-start">
			<span data-testid="interview-restart" class="contents"><Button variant="secondary" size="sm" onclick={start}>{step === 'done' ? 'Create another bot' : 'Start over'}</Button></span>
		</div>
	{/if}
</section>
