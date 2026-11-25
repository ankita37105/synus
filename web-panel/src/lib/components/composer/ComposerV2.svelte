<script lang="ts">
	// Design system v2 target composer (Phase 0: a visual composition, not wired to the hub).
	// A rounded island: "+" attach on the left, an autosizing field ("Message <Bot>") with @mentions,
	// paste/drop to attach, and on the right a mic that becomes Send once there is something to send.
	// While the bot works, Send's slot becomes Stop and a new message is picked up at its next turn.
	// Phase 1 folds these parts into Composer.svelte (see docs/design/components/ComposerV2.md).
	import { tick, untrack } from 'svelte';
	import type { BotSummary } from '$lib/bots/types';
	import Icon from '$lib/components/Icon.svelte';
	import UploadChip from '$lib/components/UploadChip.svelte';
	import DropZone from './DropZone.svelte';
	import MentionMenu from './MentionMenu.svelte';
	import MicButton from './MicButton.svelte';
	import { activeMention, insertMention, mentionHandle } from './mentions';
	import { pasteFiles, pasteHasText, splitUploadable } from './files';
	import { toast } from '$lib/state/toast.svelte';
	import { errMessage } from '$lib/api/client';
	import { voiceFile, type RecorderEnv, type RecorderSnapshot } from './recorder';

	interface Props {
		botName: string;
		/** who can be @mentioned */
		bots?: BotSummary[];
		running?: boolean;
		/** return false to keep the draft (send failed) */
		onsend: (text: string, files: File[]) => void | boolean | Promise<void | boolean>;
		onstop?: () => void;
		disabled?: boolean;
		initialText?: string;
		initialFiles?: File[];
		/** design kit only: show the mention menu for initialText without focus */
		previewMention?: boolean;
		/** design kit only: show the mic in this state */
		micPreview?: RecorderSnapshot;
		/** browser APIs for the mic (tests/kit); default: the real browser */
		micEnv?: RecorderEnv;
		maxRecordMs?: number;
		/** speech to text (api.transcribe). Given: a recording becomes editable text in the field, not
		 *  an attachment, and is never sent by itself. Not given: the recording is attached as a file. */
		transcribe?: (audio: Blob) => Promise<string>;
	}
	let {
		botName,
		bots = [],
		running = false,
		onsend,
		onstop,
		disabled = false,
		initialText = '',
		initialFiles = [],
		previewMention = false,
		micPreview,
		micEnv,
		maxRecordMs,
		transcribe
	}: Props = $props();

	const uid = $props.id();
	const listId = `${uid}-mentions`;
	let text = $state(untrack(() => initialText));
	let files = $state<File[]>(untrack(() => [...initialFiles]));
	let caret = $state(untrack(() => initialText.length));
	let focused = $state(false);
	let sending = $state(false);
	let note = $state<string | null>(null);
	let micNote = $state<string | null>(null);
	let micState = $state<RecorderSnapshot['state']>('idle');
	let el = $state<HTMLTextAreaElement | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);
	let menu = $state<ReturnType<typeof MentionMenu> | null>(null);
	let activeId = $state<string | undefined>(undefined);
	/** the "@" the user closed the menu on (Escape), so it stays closed for that token */
	let dismissedAt = $state<number | null>(null);

	const mention = $derived(bots.length ? activeMention(text, caret) : null);
	const menuOpen = $derived(!!mention && mention.start !== dismissedAt && (focused || previewMention) && !disabled);
	$effect(() => {
		if (!mention) dismissedAt = null;
	});
	const hasContent = $derived(text.trim().length > 0 || files.length > 0);
	const micActive = $derived(micState === 'requesting' || micState === 'recording' || micState === 'stopping' || micPreview?.state === 'recording');
	const placeholder = $derived(running ? `Add a message — ${botName} will pick it up` : `Message ${botName}`);

	function resize() {
		if (!el) return;
		el.style.height = 'auto';
		el.style.height = `${Math.min(el.scrollHeight, 200)}px`;
	}
	$effect(() => {
		void text;
		resize();
	});
	function syncCaret() {
		if (el) caret = el.selectionStart ?? text.length;
	}

	function addFiles(list: File[]) {
		const { ok, problems } = splitUploadable(list);
		if (ok.length) files = [...files, ...ok];
		note = problems.length ? problems.join(' ') : null;
	}
	function removeFile(i: number) {
		files = files.filter((_, j) => j !== i);
		el?.focus();
	}
	function onPick(e: Event) {
		const input = e.target as HTMLInputElement;
		addFiles(Array.from(input.files ?? []));
		input.value = '';
	}
	function onPaste(e: ClipboardEvent) {
		const got = pasteFiles(e);
		if (!got.length) return;
		addFiles(got);
		if (!pasteHasText(e)) e.preventDefault();
	}

	async function pick(bot: BotSummary) {
		if (!mention) return;
		const r = insertMention(text, mention.start, caret, mentionHandle(bot));
		text = r.text;
		caret = r.caret;
		await tick();
		el?.focus();
		el?.setSelectionRange(r.caret, r.caret);
	}

	function onkeydown(e: KeyboardEvent) {
		if (menuOpen && menu?.handleKey(e)) return;
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			void submit();
		}
	}

	async function submit() {
		if (!hasContent || sending || disabled || transcribing) return;
		const content = text.trim();
		const out = [...files];
		sending = true;
		try {
			const ok = await onsend(content, out);
			if (ok !== false) {
				text = '';
				files = [];
				caret = 0;
				note = null;
			}
		} catch (err) {
			note = err instanceof Error && err.message ? err.message : 'Could not send the message. Try again.';
		} finally {
			sending = false;
		}
	}

	let transcribing = $state(false);
	async function onRecorded(blob: Blob) {
		if (!transcribe) {
			files = [...files, voiceFile(blob)];
			void tick().then(() => el?.focus());
			return;
		}
		transcribing = true;
		note = null;
		try {
			const said = (await transcribe(blob)).trim();
			if (!said) {
				note = 'Could not hear anything in that recording. Try again.';
			} else {
				// insert where the caret is, with a space between it and the neighbouring words
				const at = Math.min(caret, text.length);
				const before = text.slice(0, at);
				const after = text.slice(at);
				const lead = before && !/\s$/.test(before) ? ' ' : '';
				const tail = after && !/^\s/.test(after) ? ' ' : '';
				text = `${before}${lead}${said}${tail}${after}`;
				caret = (before + lead + said).length;
			}
		} catch (e) {
			note = errMessage(e);
			toast.err(e);
		} finally {
			transcribing = false;
		}
		await tick();
		el?.focus();
		el?.setSelectionRange(caret, caret);
	}

	export function focus() {
		el?.focus();
	}
</script>

<DropZone onfiles={addFiles} {disabled}>
	<div class="island relative px-2 pb-2 pt-2" data-testid="composer-v2" data-running={running}>
		{#if files.length}
			<div class="flex flex-wrap gap-1.5 px-1.5 pb-2 pt-0.5" data-testid="composer-v2-files">
				{#each files as f, i (f.name + f.size + i)}
					<UploadChip file={f} status={sending ? 'uploading' : 'ready'} onremove={() => removeFile(i)} />
				{/each}
			</div>
		{/if}
		<div class="flex items-end gap-1.5">
			<input bind:this={fileInput} type="file" multiple class="hidden" onchange={onPick} data-testid="composer-v2-attach-input" />
			<button
				type="button"
				class="pressable flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-40"
				aria-label="Attach files"
				title="Attach files (or paste, or drop them here)"
				data-testid="composer-v2-attach"
				{disabled}
				onclick={() => fileInput?.click()}
			>
				<Icon name="plus" size={18} />
			</button>
			<textarea
				bind:this={el}
				bind:value={text}
				rows="1"
				{placeholder}
				{disabled}
				aria-label="Message {botName}"
				role="combobox"
				aria-autocomplete="list"
				aria-haspopup="listbox"
				aria-expanded={menuOpen}
				aria-controls={menuOpen ? listId : undefined}
				aria-activedescendant={menuOpen ? activeId : undefined}
				data-testid="composer-v2-input"
				class="block min-h-9 flex-1 resize-none bg-transparent px-1 py-[7px] text-[16px] text-fg placeholder:text-subtle focus:outline-none md:text-base"
				{onkeydown}
				oninput={() => {
					syncCaret();
					note = null;
				}}
				onkeyup={syncCaret}
				onclick={syncCaret}
				onselect={syncCaret}
				onpaste={onPaste}
				onfocus={() => (focused = true)}
				onblur={() => (focused = false)}
			></textarea>
			<div class="flex shrink-0 items-center gap-1.5">
				{#if running && hasContent && !micActive}
					<button
						type="button"
						class="pressable flex h-9 w-9 items-center justify-center rounded-full border border-border-strong text-fg hover:bg-hover focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring"
						aria-label="Stop {botName}"
						title="Stop"
						data-testid="composer-v2-stop"
						onclick={() => onstop?.()}
					>
						<Icon name="stop" size={14} />
					</button>
				{/if}
				{#if hasContent && !micActive}
					<button
						type="button"
						class="pressable flex h-9 w-9 items-center justify-center rounded-full bg-inverse text-on-inverse hover:opacity-85 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-25"
						aria-label={running ? `Send, ${botName} picks it up at its next step` : 'Send'}
						title="Send (Enter)"
						data-testid="composer-v2-send"
						disabled={sending || disabled || transcribing}
						onclick={submit}
					>
						<Icon name="arrow-up" size={17} />
					</button>
				{:else if running && !micActive}
					<button
						type="button"
						class="pressable flex h-9 w-9 items-center justify-center rounded-full bg-inverse text-on-inverse hover:opacity-85 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
						aria-label="Stop {botName}"
						title="Stop"
						data-testid="composer-v2-stop"
						onclick={() => onstop?.()}
					>
						<Icon name="stop" size={14} />
					</button>
				{:else}
					<MicButton
						env={micEnv}
						preview={micPreview}
						maxMs={maxRecordMs}
						{disabled}
						inlineMessage={false}
						onrecorded={onRecorded}
						onstatechange={(s) => (micState = s.state)}
						onerror={(m) => (micNote = m)}
					/>
				{/if}
			</div>
		</div>
		{#if transcribing}
			<p class="px-3 pb-0.5 pt-1.5 text-micro text-muted" role="status" data-testid="composer-v2-transcribing">Transcribing…</p>
		{:else if note || micNote}
			<p class="px-3 pb-0.5 pt-1.5 text-micro text-muted" role="status" data-testid="composer-v2-note">{note ?? micNote}</p>
		{/if}
		{#if menuOpen && mention}
			<div class="absolute bottom-full left-2 z-popover mb-2 w-[min(320px,calc(100%-16px))]">
				<MentionMenu bind:this={menu} bind:activeId id={listId} query={mention.query} {bots} onselect={pick} onclose={() => (dismissedAt = mention?.start ?? null)} />
			</div>
		{/if}
	</div>
</DropZone>
