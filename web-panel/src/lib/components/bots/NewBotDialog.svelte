<script lang="ts" module>
	import { COLORS, SHAPES, isBotColor, isBotShape } from '$lib/bots/look';
	import type { BotLook } from '$lib/bots/types';

	export const NEW_NAME_MAX = 40;
	export const NEW_LABEL_MAX = 24;
	export const NEW_INSTRUCTIONS_MAX = 8000;

	/** the first problem with the form, as a sentence, or null when it can be saved */
	export function validateNewBot(name: string, label: string, instructions: string): string | null {
		const n = name.trim();
		if (!n) return 'Give this bot a name.';
		if (n.length > NEW_NAME_MAX) return `Keep the name to ${NEW_NAME_MAX} characters or fewer.`;
		if (label.trim().length > NEW_LABEL_MAX) return `Keep the label to ${NEW_LABEL_MAX} characters or fewer.`;
		if (instructions.length > NEW_INSTRUCTIONS_MAX)
			return `Instructions can be up to ${NEW_INSTRUCTIONS_MAX.toLocaleString('en-US')} characters.`;
		return null;
	}

	/** a random look; `rand` is injectable for tests */
	export function randomLook(rand: () => number = Math.random): BotLook {
		const shape = SHAPES[Math.floor(rand() * SHAPES.length)] ?? 'orb';
		const color = COLORS[Math.floor(rand() * COLORS.length)]?.index ?? 6;
		return { shape, color };
	}

	export interface ModelDraft {
		name: string;
		label: string;
		instructions: string;
		shape: string;
		color: number;
	}

	/** a model draft that fits the form, or null when any part is unusable (the keyword draft is used instead) */
	export function usableModelDraft(d: ModelDraft | null | undefined): (ModelDraft & { look: BotLook }) | null {
		if (!d || !isBotShape(d.shape) || !isBotColor(d.color)) return null;
		const name = (d.name ?? '').trim();
		const label = (d.label ?? '').trim();
		const instructions = (d.instructions ?? '').trim();
		if (!name || validateNewBot(name, label, instructions)) return null;
		return { ...d, name, label, instructions, look: { shape: d.shape, color: d.color } };
	}

	/** the wire body for bots.create from the form values */
	export function newBotBody(
		v: { name: string; label: string; instructions: string; look: BotLook },
		folderId?: string | null,
		projectId?: string | null
	) {
		return {
			name: v.name.trim(),
			label: v.label.trim(),
			instructions: v.instructions.trim(),
			avatar: { shape: v.look.shape, color: v.look.color },
			folder_id: folderId ?? null,
			...(projectId ? { project_id: projectId } : {})
		};
	}
</script>

<script lang="ts">
	import { tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Textarea from '$lib/components/Textarea.svelte';
	import MicButton from '$lib/components/composer/MicButton.svelte';
	import type { RecorderEnv } from '$lib/components/composer/recorder';
	import BotAvatar from './BotAvatar.svelte';
	import LookPicker from './settings/LookPicker.svelte';
	import { EXAMPLE_CHIPS, draftFromAnswer, draftInstructions, previewText } from './newBotDraft';

	interface Props {
		open?: boolean;
		folderId?: string | null;
		/** the bot is made inside this project */
		projectId?: string | null;
		onclose?: () => void;
		/** speech to text; default api.transcribe */
		transcribe?: (audio: Blob) => Promise<string>;
		/** browser APIs for the mic (tests) */
		micEnv?: RecorderEnv;
		/** model-written first draft; default api.draftBot. Any failure falls back to the keyword draft. */
		draft?: (goal: string, signal: AbortSignal) => Promise<ModelDraft>;
	}
	let {
		open = $bindable(false),
		folderId = null,
		projectId = null,
		onclose,
		transcribe = (b: Blob) => api.transcribe(b),
		micEnv,
		draft = (g: string, signal: AbortSignal) => api.draftBot(g, signal)
	}: Props = $props();

	let step = $state<'ask' | 'review'>('ask');
	let answer = $state('');
	let name = $state('');
	let label = $state('');
	let instructions = $state('');
	let editingInstructions = $state(false);
	let look = $state<BotLook>(randomLook());
	let saving = $state(false);
	let error = $state('');
	let attempted = $state(false);
	let transcribing = $state(false);
	let micNote = $state('');
	let drafting = $state(false);
	let draftAbort: AbortController | null = null;
	let formEl = $state<HTMLFormElement>();

	/** move focus once the step's fields are in the DOM (the old focused control was removed) */
	async function focusIn(selector: string) {
		await tick();
		formEl?.querySelector<HTMLElement>(selector)?.focus();
	}

	// each time the dialog opens it starts at the question with a fresh random look
	let wasOpen = false;
	$effect(() => {
		if (open && !wasOpen) {
			step = 'ask';
			answer = '';
			name = '';
			label = '';
			instructions = '';
			editingInstructions = false;
			look = randomLook();
			error = '';
			attempted = false;
			saving = false;
			transcribing = false;
			micNote = '';
			cancelDraft();
		}
		if (!open && wasOpen) cancelDraft();
		wasOpen = open;
	});

	function pick(text: string) {
		answer = text;
	}

	function cancelDraft() {
		draftAbort?.abort();
		draftAbort = null;
		drafting = false;
	}

	function showReview(d: { name: string; label: string; instructions: string }) {
		name = d.name;
		label = d.label;
		instructions = d.instructions;
		editingInstructions = false;
		error = '';
		step = 'review';
		void focusIn('#new-bot-name');
	}

	/** ask the hub for a model-written draft; stays on the question when cancelled, uses the keyword draft on any error */
	async function toReview() {
		if (drafting) return;
		const goal = answer;
		const ctl = new AbortController();
		draftAbort = ctl;
		drafting = true;
		let d: ReturnType<typeof usableModelDraft> = null;
		try {
			d = usableModelDraft(await draft(goal, ctl.signal));
		} catch {
			d = null;
		}
		if (draftAbort !== ctl || ctl.signal.aborted) return; // cancelled or dialog reopened
		draftAbort = null;
		drafting = false;
		if (d) {
			look = d.look;
			showReview(d);
		} else {
			showReview(draftFromAnswer(goal));
		}
	}

	/** skip the question and fill the form by hand */
	function setUpMyself() {
		cancelDraft();
		name = '';
		label = '';
		instructions = '';
		editingInstructions = true;
		error = '';
		step = 'review';
		void focusIn('#new-bot-name');
	}

	function backToAsk() {
		step = 'ask';
		void focusIn('[data-testid="new-bot-ask"] textarea');
	}

	function editInstructions() {
		editingInstructions = true;
		void focusIn('[data-testid="new-bot-review"] textarea');
	}

	async function onRecorded(blob: Blob) {
		transcribing = true;
		micNote = '';
		try {
			const said = (await transcribe(blob)).trim();
			if (!said) micNote = 'Could not hear anything in that recording. Try again.';
			else answer = answer.trim() ? `${answer.trimEnd()} ${said}` : said;
		} catch (e) {
			const status = (e as { status?: number })?.status;
			micNote =
				status === 404 || status === 501
					? 'This server cannot turn speech into text yet. Type it instead.'
					: errMessage(e);
		} finally {
			transcribing = false;
		}
	}

	function regenerateInstructions() {
		instructions = draftInstructions(name, answer);
	}

	const problem = $derived(validateNewBot(name, label, instructions));
	const nameErr = $derived(attempted && !name.trim() ? problem ?? undefined : undefined);

	function close() {
		open = false;
		onclose?.();
	}

	async function submit(e?: Event) {
		e?.preventDefault();
		if (saving) return;
		if (step === 'ask') {
			if (answer.trim()) void toReview();
			return;
		}
		attempted = true;
		error = problem ?? '';
		if (problem) return;
		saving = true;
		try {
			const bot = await bots.create(newBotBody({ name, label, instructions, look }, folderId, projectId));
			close();
			await goto(botHref(bot));
		} catch (err) {
			error = errMessage(err);
		} finally {
			saving = false;
		}
	}
</script>

<Modal {open} title="New bot" width="max-w-lg" onclose={close}>
	<form class="flex flex-col gap-4" data-testid="new-bot-dialog" data-step={step} onsubmit={submit} novalidate bind:this={formEl}>
		{#if step === 'ask'}
			<div class="flex flex-col gap-3" data-testid="new-bot-ask">
				<Textarea
					label="What's the main thing you want this bot to do?"
					bind:value={answer}
					rows={4}
					spellcheck
					placeholder="Tell it in your own words, like you would a new coworker."
				/>
				<div class="flex items-center gap-2">
					<MicButton
						env={micEnv}
						inlineMessage={false}
						idleLabel="Describe it with your voice"
						unavailableLabel="Voice input unavailable"
						disabled={transcribing}
						onrecorded={onRecorded}
						onerror={(m) => (micNote = m ?? '')}
					/>
					<p class="text-xs text-muted" role="status" data-testid="new-bot-mic-note">
						{#if transcribing}Transcribing…{:else if micNote}{micNote}{:else}Or say it out loud.{/if}
					</p>
				</div>
				<div class="flex flex-wrap gap-2" role="group" aria-label="Examples" data-testid="new-bot-examples">
					{#each EXAMPLE_CHIPS as ex (ex)}
						<button
							type="button"
							class="min-h-[32px] coarse:min-h-11 rounded-full border border-border bg-raised px-3 py-1 text-left text-xs text-fg-2 hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent"
							onclick={() => pick(ex)}>{ex}</button
						>
					{/each}
				</div>
					<div role="status" data-testid="new-bot-drafting">
						{#if drafting}
							<div class="flex items-center gap-2 text-sm text-muted">
								<span class="inline-block size-3.5 animate-spin rounded-full border-2 border-border border-t-accent" aria-hidden="true"></span>
								Drafting…
								<button type="button" class="text-xs underline hover:text-fg-2 coarse:min-h-11 coarse:px-2" data-testid="new-bot-draft-cancel" onclick={cancelDraft}
									>Cancel</button
								>
							</div>
						{/if}
					</div>
				<button
					type="button"
					class="self-start text-xs text-muted underline hover:text-fg-2 coarse:min-h-11 coarse:px-2"
					data-testid="new-bot-manual"
					onclick={setUpMyself}>Set it up myself</button
				>
			</div>
		{:else}
			<div class="flex flex-col gap-4" data-testid="new-bot-review">
				<div class="flex items-center gap-3">
					<BotAvatar {look} size={56} />
					<div class="min-w-0 flex-1">
						<Input id="new-bot-name" label="Name" bind:value={name} required autocomplete="off" placeholder="Atlas" error={nameErr} />
					</div>
				</div>
				<Input
					label="Label"
					bind:value={label}
					autocomplete="off"
					placeholder="Research"
					hint="Optional. Shown as a small chip next to the name."
				/>
				{#if label.trim()}
					<span
						class="-mt-2 inline-flex w-fit rounded-full bg-raised px-2.5 py-0.5 text-xs text-fg-2"
						data-testid="new-bot-label-chip">{label.trim()}</span
					>
				{/if}
				<fieldset class="flex flex-col gap-2">
					<legend class="label">Look</legend>
					<LookPicker bind:look compact />
				</fieldset>
				{#if editingInstructions}
					<Textarea
						label="Instructions"
						bind:value={instructions}
						rows={6}
						spellcheck
						placeholder="What is this bot for? Describe its job, tone and anything it should always or never do."
						hint="Optional. You can change this any time."
					/>
					{#if answer.trim()}
						<button type="button" class="self-start text-xs text-muted underline hover:text-fg-2 coarse:min-h-11 coarse:px-2" onclick={regenerateInstructions}
							>Start over from my answer</button
						>
					{/if}
				{:else}
					<div class="flex flex-col gap-1.5" data-testid="new-bot-instructions-preview">
						<div class="flex items-center justify-between">
							<span class="label">Instructions</span>
							<button type="button" class="text-xs text-muted underline hover:text-fg-2 coarse:min-h-11 coarse:px-2" onclick={editInstructions}
								>Edit instructions</button
							>
						</div>
						<p class="whitespace-pre-line rounded-lg bg-raised px-3 py-2 text-sm text-fg-2">
							{previewText(instructions) || 'No instructions yet. You can add them any time.'}
						</p>
					</div>
				{/if}
				<p class="text-xs text-muted" data-testid="new-bot-where">
					Runs on your default computer. You can move it in the bot's settings.
				</p>
			</div>
		{/if}
		{#if error}<p class="text-sm text-danger" role="alert" data-testid="new-bot-error">{error}</p>{/if}
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">{step === 'ask' ? 'Next' : 'Create bot'}</button>
	</form>
	{#snippet footer()}
		{#if step === 'ask'}
			<Button variant="ghost" onclick={close}>Cancel</Button>
			<Button variant="primary" loading={drafting} disabled={!answer.trim()} onclick={() => submit()}>Next</Button>
		{:else}
			<Button variant="ghost" onclick={backToAsk}>Back</Button>
			<Button variant="primary" loading={saving} onclick={() => submit()}>Create bot</Button>
		{/if}
	{/snippet}
</Modal>
