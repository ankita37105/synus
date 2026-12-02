<script module lang="ts">
	export type ChoiceCardState = 'open' | 'pending' | 'done' | 'expired' | 'error';
	export interface ChoiceBadge {
		tone: 'ok' | 'warn' | 'err';
		label: string;
	}
	const LETTERS = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ';
	/** "A".."Z" for the first 26 options, "" after that (no key). */
	export function letterOf(i: number): string {
		return LETTERS[i] ?? '';
	}
</script>

<script lang="ts">
	// v2 choice card: a bot asks something with lettered answers (A / B / C), or asks for an approval.
	// Visual successor of ApprovalCard. Layout: title, subtitle, optional consequence badge and
	// a folded monospace detail, then one full-width row per option. Once picked it shrinks to one
	// line with the chosen letter and a check. Letter keys pick while the card has focus.
	import { onDestroy, tick, type Snippet } from 'svelte';
	import type { ChoiceOption } from '$lib/bots/types';
	import Badge from '../Badge.svelte';
	import Icon from '../Icon.svelte';
	import Spinner from '../Spinner.svelte';

	interface Props {
		title: string;
		subtitle?: string;
		options: ChoiceOption[];
		/** chosen option value (or `textValue` for a typed answer) */
		picked?: string;
		/** typed answer when the free-text row was used */
		pickedText?: string;
		onpick: (value: string, text?: string) => void | Promise<void>;
		allowText?: boolean;
		textPlaceholder?: string;
		/** value sent to onpick for a typed answer */
		textValue?: string;
		badge?: ChoiceBadge;
		/** monospace preview: the command, the email body, a list of writes */
		detail?: string;
		/** label for the detail block, read by screen readers */
		detailLabel?: string;
		dismissible?: boolean;
		ondismiss?: () => void;
		state?: ChoiceCardState;
		error?: string;
		/** show "Undo" after a pick: true = 5 s, a number = that many seconds */
		undoable?: boolean | number;
		onundo?: () => void;
		/** tighter layout for phones and narrow panes */
		compact?: boolean;
		/** extra body under the title (open/error states), before the detail and options */
		children?: Snippet;
		/** extra content under the options (open/error states), e.g. a custom answer form */
		footer?: Snippet;
		/** extra classes on the root */
		class?: string;
		/** data-testid of the options list (callers that keep older test ids) */
		listTestId?: string;
	}

	let {
		title,
		subtitle,
		options,
		picked = $bindable(),
		pickedText = $bindable(),
		onpick,
		allowText = false,
		textPlaceholder = 'Something else…',
		textValue = 'text',
		badge,
		detail,
		detailLabel = 'Details',
		dismissible = false,
		ondismiss,
		state: cardState = $bindable('open'),
		error,
		undoable = false,
		onundo,
		compact = false,
		children,
		footer,
		class: cls = '',
		listTestId
	}: Props = $props();

	const uid = $props.id();
	let root = $state<HTMLDivElement | null>(null);
	let draft = $state('');
	let showDetail = $state(false);
	let localError = $state('');
	let announce = $state('');
	let undoLeft = $state(0);
	let timer: ReturnType<typeof setInterval> | null = null;

	const busy = $derived(cardState === 'pending');
	const locked = $derived(cardState === 'pending' || cardState === 'done' || cardState === 'expired');
	const pickedIndex = $derived(options.findIndex((o) => o.value === picked));
	const pickedOption = $derived(pickedIndex >= 0 ? options[pickedIndex] : undefined);
	const isTextPick = $derived(picked !== undefined && picked === textValue && pickedIndex < 0);
	const pickedLabel = $derived(pickedOption?.label ?? (isTextPick ? (pickedText ?? '') : (picked ?? '')));
	const errText = $derived(error || localError || 'That did not go through.');
	const longDetail = $derived(!!detail && (detail.split('\n').length > 3 || detail.length > 220));
	const undoSeconds = $derived(undoable === true ? 5 : typeof undoable === 'number' ? undoable : 0);

	function stopTimer() {
		if (timer) clearInterval(timer);
		timer = null;
		undoLeft = 0;
	}
	onDestroy(stopTimer);

	function startUndo() {
		stopTimer();
		if (!undoSeconds) return;
		undoLeft = undoSeconds;
		timer = setInterval(() => {
			undoLeft -= 1;
			if (undoLeft <= 0) stopTimer();
		}, 1000);
	}

	function describe(value: string, text?: string) {
		const i = options.findIndex((o) => o.value === value);
		return i >= 0 ? `${letterOf(i) ? letterOf(i) + ': ' : ''}${options[i].label}` : (text ?? value);
	}

	async function pick(value: string, text?: string) {
		if (locked) return;
		const hadFocus = !!root && root.contains(document.activeElement);
		picked = value;
		pickedText = text;
		localError = '';
		let result: void | Promise<void>;
		try {
			result = onpick(value, text);
			if (result && typeof (result as Promise<void>).then === 'function') {
				cardState = 'pending';
				announce = `Sending ${describe(value, text)}…`;
				await result;
			}
			cardState = 'done';
			announce = `Chose ${describe(value, text)}`;
			startUndo();
		} catch (e) {
			cardState = 'error';
			localError = e instanceof Error && e.message ? e.message : '';
			announce = `Could not send ${describe(value, text)}. ${error || localError || ''}`.trim();
		}
		if (hadFocus) {
			// the rows are gone or changed: keep keyboard focus on the card
			await tick();
			root?.focus();
		}
	}

	function sendText() {
		const t = draft.trim();
		if (!t) return;
		void pick(textValue, t).then(() => {
			if (cardState === 'done') draft = '';
		});
	}

	function retry() {
		const v = picked;
		const t = pickedText;
		cardState = 'open';
		if (v !== undefined) void pick(v, t);
	}

	function undo() {
		stopTimer();
		picked = undefined;
		pickedText = undefined;
		cardState = 'open';
		announce = 'Choice undone';
		onundo?.();
		void tick().then(() => root?.querySelector<HTMLElement>('[data-testid="choice-option"]')?.focus());
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
		const t = e.target as HTMLElement | null;
		if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return;
		if (e.key === 'Escape' && dismissible && cardState !== 'pending') {
			e.preventDefault();
			ondismiss?.();
			return;
		}
		if (locked || e.key.length !== 1) return;
		const i = LETTERS.indexOf(e.key.toUpperCase());
		if (i < 0 || i >= options.length) return;
		e.preventDefault();
		void pick(options[i].value);
	}

	const clamp = 'display:-webkit-box;-webkit-line-clamp:3;-webkit-box-orient:vertical;overflow:hidden;';
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
	bind:this={root}
	tabindex="-1"
	role="group"
	aria-labelledby="{uid}-title"
	aria-describedby={subtitle ? `${uid}-sub` : undefined}
	aria-keyshortcuts={!locked && options.length ? options.slice(0, 26).map((_, i) => letterOf(i)).join(' ') : undefined}
	class="choice rise relative rounded-[20px] bg-bubble-bot text-fg outline-none focus-visible:outline-2 {compact
		? 'p-3'
		: 'p-4'} {cardState === 'expired' ? 'opacity-60' : ''} {cardState === 'done' ? 'py-2.5' : ''} {cls}"
	data-testid="choice-card"
	data-state={cardState}
	data-picked={picked ?? ''}
	{onkeydown}
>
	{#if cardState === 'done'}
		<!-- settled: one compact row -->
		<div class="flex min-w-0 items-center gap-2.5" data-testid="choice-picked">
			<span id="{uid}-title" class="sr-only">{title}</span>
			{#if pickedOption && letterOf(pickedIndex)}
				<span class="key key-done" aria-hidden="true">{letterOf(pickedIndex)}</span>
			{/if}
			<span class="min-w-0 truncate text-sm {pickedOption?.tone === 'danger' ? 'text-danger' : 'text-fg-2'}" title={pickedLabel}>
				{#if isTextPick}<span class="text-subtle">You said </span>“{pickedLabel}”{:else}{pickedLabel}{/if}
			</span>
			<span class="min-w-0 flex-1 truncate text-meta text-subtle {compact ? 'hidden' : ''}">{title}</span>
			{#if undoLeft > 0}
				<button
					type="button"
					class="pressable shrink-0 rounded-full px-2.5 py-1 {compact ? 'ml-auto' : ''} text-meta text-muted hover:bg-hover hover:text-fg"
					data-testid="choice-undo"
					onclick={undo}
				>
					Undo <span class="tabular-nums text-subtle">{undoLeft}s</span>
				</button>
			{/if}
			<Icon name="check" size={16} class="ml-auto shrink-0 text-done {undoLeft > 0 ? '!ml-0' : ''}" />
		</div>
	{:else if cardState === 'expired'}
		<div class="flex min-w-0 items-center gap-2.5" data-testid="choice-expired">
			<Icon name="clock" size={16} class="shrink-0 text-subtle" />
			<span id="{uid}-title" class="min-w-0 truncate text-sm text-muted">{title}</span>
			<span class="ml-auto shrink-0 text-meta text-subtle">No longer needed</span>
		</div>
	{:else}
		<div class="flex items-start gap-3 {dismissible ? 'pr-8' : ''}">
			<div class="min-w-0 flex-1">
				<h3 id="{uid}-title" class="text-label text-fg">{title}</h3>
				{#if subtitle}
					<p id="{uid}-sub" class="mt-0.5 text-sm text-muted">{subtitle}</p>
				{/if}
			</div>
			{#if badge}
				<span class="mt-0.5 shrink-0" data-testid="choice-badge" data-tone={badge.tone}>
					<Badge tone={badge.tone}>{badge.label}</Badge>
				</span>
			{/if}
		</div>
		{#if dismissible}
			<button
				type="button"
				class="pressable absolute right-2 top-2 grid h-8 w-8 place-items-center rounded-full text-subtle hover:bg-hover hover:text-fg disabled:opacity-40"
				aria-label="Dismiss: {title}"
				data-testid="choice-dismiss"
				disabled={busy}
				onclick={() => ondismiss?.()}
			>
				<Icon name="x" size={16} />
			</button>
		{/if}

		{@render children?.()}

		{#if detail}
			<div class="mt-3 rounded-ctl bg-bg">
				<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
				<pre
					id="{uid}-detail"
					class="whitespace-pre-wrap break-words px-3 py-2 font-mono text-meta leading-relaxed text-fg-2 {showDetail ? 'max-h-72 overflow-y-auto' : ''}"
					style="letter-spacing:0;{longDetail && !showDetail ? clamp : ''}"
					tabindex="0"
					aria-label={detailLabel}
					data-testid="choice-detail">{detail}</pre>
				{#if longDetail}
					<button
						type="button"
						class="pressable flex w-full items-center gap-1 px-3 py-1.5 text-meta text-subtle hover:text-fg"
						aria-expanded={showDetail}
						aria-controls="{uid}-detail"
						data-testid="choice-detail-toggle"
						onclick={() => (showDetail = !showDetail)}
					>
						<Icon name="chevron-down" size={12} class="transition-transform {showDetail ? 'rotate-180' : ''}" />
						{showDetail ? 'Show less' : 'Show all'}
					</button>
				{/if}
			</div>
		{/if}

		<ul class="mt-3 flex flex-col gap-1" aria-label="Choices" data-testid={listTestId}>
			{#each options as o, i (o.value)}
				{@const chosen = picked === o.value && (busy || cardState === 'error')}
				<li>
					<button
						type="button"
						class="row pressable group flex w-full items-center gap-3 rounded-ctl px-2.5 text-left {compact
							? 'min-h-11 py-2'
							: 'min-h-11 py-2.5'} {chosen ? 'bg-active' : 'hover:bg-hover'} {o.tone === 'danger' ? 'text-danger' : 'text-fg'} disabled:cursor-default"
						disabled={busy}
						aria-keyshortcuts={letterOf(i) || undefined}
						aria-label={o.ariaLabel}
						aria-busy={chosen && busy ? 'true' : undefined}
						data-testid="choice-option"
						data-value={o.value}
						data-tone={o.tone ?? 'default'}
						onclick={() => pick(o.value)}
					>
						{#if letterOf(i)}
							<span class="key {o.tone === 'danger' ? 'key-danger' : ''} {chosen ? 'key-on' : ''}" aria-hidden="true">{letterOf(i)}</span>
						{/if}
						<span class="min-w-0 flex-1 {compact ? 'flex flex-col' : 'flex items-baseline gap-3'}">
							<span class="min-w-0 break-words text-sm font-medium">{o.label}</span>
							{#if o.hint}
								<span class="min-w-0 text-meta text-subtle {compact ? '' : 'ml-auto shrink-0 text-right'}">{o.hint}</span>
							{/if}
						</span>
						{#if chosen && busy}
							<span class="shrink-0 text-muted"><Spinner size={14} /></span>
						{/if}
					</button>
				</li>
			{/each}
		</ul>

		{#if allowText}
			<form
				class="mt-2 flex items-center gap-2 rounded-ctl border border-input-border bg-bg pl-3 pr-1 focus-within:border-accent hover:border-input-border-hover"
				data-testid="choice-text-form"
				onsubmit={(e) => {
					e.preventDefault();
					sendText();
				}}
			>
				<input
					bind:value={draft}
					class="min-h-10 min-w-0 flex-1 bg-transparent text-sm text-fg outline-none placeholder:text-subtle"
					placeholder={textPlaceholder}
					aria-label="Your own answer"
					disabled={busy}
					data-testid="choice-text"
				/>
				<button
					type="submit"
					class="pressable grid h-8 w-8 shrink-0 place-items-center rounded-full bg-inverse text-on-inverse disabled:opacity-30"
					aria-label="Send answer"
					disabled={busy || !draft.trim()}
					data-testid="choice-text-send"
				>
					{#if busy && isTextPick}<Spinner size={14} />{:else}<Icon name="arrow-up" size={16} />{/if}
				</button>
			</form>
		{/if}

		{@render footer?.()}

		{#if cardState === 'error'}
			<div class="mt-3 flex items-center gap-2 rounded-ctl bg-danger-soft px-3 py-2 text-sm text-danger" data-testid="choice-error">
				<Icon name="x" size={14} class="shrink-0" />
				<span class="min-w-0 flex-1">{errText}</span>
				<button
					type="button"
					class="pressable shrink-0 rounded-full px-2.5 py-1 {compact ? 'ml-auto' : ''} text-meta font-medium hover:bg-hover"
					data-testid="choice-retry"
					onclick={retry}
				>
					Try again
				</button>
			</div>
		{/if}
	{/if}

	<p class="sr-only" aria-live="polite" data-testid="choice-live">{announce}</p>
</div>

<style>
	.key {
		display: inline-grid;
		place-items: center;
		flex-shrink: 0;
		width: 24px;
		height: 24px;
		border-radius: 9999px;
		border: 1px solid var(--border-strong);
		background: var(--raised);
		color: var(--muted);
		font-family: var(--font-mono);
		font-size: var(--fs-micro);
		font-weight: var(--fw-medium);
		letter-spacing: 0;
		transition:
			background-color var(--dur-fast) var(--ease),
			color var(--dur-fast) var(--ease),
			border-color var(--dur-fast) var(--ease);
	}
	.row:hover:not(:disabled) .key,
	.row:focus-visible .key {
		color: var(--text);
		border-color: var(--input-border);
	}
	.key-danger {
		color: var(--st-error);
		background: var(--st-error-soft);
		border-color: transparent;
	}
	.row:hover:not(:disabled) .key-danger {
		color: var(--st-error);
		border-color: var(--st-error);
	}
	.key-on {
		background: var(--inverse);
		color: var(--on-inverse);
		border-color: transparent;
	}
	.key-done {
		width: 20px;
		height: 20px;
		background: var(--st-done-soft);
		color: var(--st-done);
		border-color: transparent;
	}
	.row:disabled:not([aria-busy='true']) {
		opacity: 0.55;
	}
</style>
