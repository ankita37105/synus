<script lang="ts" module>
	import type { BotDetail, BotLook } from '$lib/bots/types';

	export const NAME_MAX = 40;
	export const LABEL_MAX = 24;
	export const INSTRUCTIONS_MAX = 8000;
	/** biggest monthly budget the field accepts, in dollars */
	export const BUDGET_MAX = 100000;
	export const AUTO_MODEL = 'auto';

	export interface ModelOption {
		id: string;
		label: string;
		/** optional second line, e.g. the provider */
		hint?: string;
	}
	export interface ServerOption {
		id: string;
		name: string;
		online: boolean;
	}


	/** editable copy of a bot: every field the form owns, in form shape (budget as text) */
	export interface BotDraft {
		name: string;
		label: string;
		look: BotLook;
		instructions: string;
		model: string;
		placement: string;
		notify: boolean;
		memoryPolicy: BotDetail['memoryPolicy'];
		rules: string;
		allow: string[];
		block: string[];
		reviewer: BotDetail['reviewer'];
		budget: string;
	}

	export function toDraft(b: BotDetail): BotDraft {
		return {
			name: b.name ?? '',
			label: b.label ?? '',
			look: { shape: b.look.shape, color: b.look.color },
			instructions: b.instructions ?? '',
			model: b.model || AUTO_MODEL,
			placement: b.placement || 'Auto',
			notify: !!b.notify,
			memoryPolicy: b.memoryPolicy ?? 'shared+private',
			rules: b.rules ?? '',
			allow: [...(b.allow ?? [])],
			block: [...(b.block ?? [])],
			reviewer: b.reviewer ?? 'off',
			budget: b.budgetCents != null ? centsToText(b.budgetCents) : ''
		};
	}

	export function centsToText(c: number): string {
		return c % 100 === 0 ? String(c / 100) : (c / 100).toFixed(2);
	}
	export function money(c: number): string {
		return c % 100 === 0 ? `$${(c / 100).toLocaleString('en-US')}` : `$${(c / 100).toFixed(2)}`;
	}

	export interface DraftErrors {
		name?: string;
		label?: string;
		instructions?: string;
		budget?: string;
	}
	export function validate(d: BotDraft): DraftErrors {
		const e: DraftErrors = {};
		const name = d.name.trim();
		if (!name) e.name = 'Give this bot a name.';
		else if (name.length > NAME_MAX) e.name = `Keep the name to ${NAME_MAX} characters or fewer.`;
		if (d.label.trim().length > LABEL_MAX) e.label = `Keep the label to ${LABEL_MAX} characters or fewer.`;
		if (d.instructions.length > INSTRUCTIONS_MAX)
			e.instructions = `Instructions can be up to ${INSTRUCTIONS_MAX.toLocaleString('en-US')} characters.`;
		const b = d.budget.trim().replace(/^\$/, '');
		if (b && (!/^\d+(\.\d{1,2})?$/.test(b) || Number(b) > BUDGET_MAX))
			e.budget = `Enter an amount in dollars, like 20 or 12.50 (up to $${BUDGET_MAX.toLocaleString('en-US')}).`;
		return e;
	}

	/** the bot as it would be saved: base bot + cleaned draft */
	export function applyDraft(base: BotDetail, d: BotDraft): BotDetail {
		const label = d.label.trim();
		const rules = d.rules.trim();
		const b = d.budget.trim().replace(/^\$/, '');
		return {
			...base,
			name: d.name.trim(),
			label: label || undefined,
			look: { ...d.look },
			instructions: d.instructions.trim(),
			model: d.model === AUTO_MODEL ? undefined : d.model,
			placement: d.placement,
			notify: d.notify,
			memoryPolicy: d.memoryPolicy,
			rules: rules || undefined,
			allow: [...d.allow],
			block: [...d.block],
			reviewer: d.reviewer,
			budgetCents: b ? Math.round(Number(b) * 100) : undefined
		};
	}
</script>

<script lang="ts">
	// Bot settings for the right panel (design system v2). Fits the 360px panel and widens to a
	// two-column layout (section title left, fields right) from ~640px via a container query.
	// The form edits a local draft; a sticky Save / Cancel bar appears once anything changed.
	import { tick, untrack } from 'svelte';
	import { fly } from 'svelte/transition';
	import { dur } from '$lib/util/a11y';
	import { usageText } from '$lib/api/routines';
	import type { BotUsage } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Input from '$lib/components/Input.svelte';
	import Menu from '$lib/components/Menu.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import Textarea from '$lib/components/Textarea.svelte';
	import Switch from '$lib/components/agent/Switch.svelte';
	import ChipInput from './ChipInput.svelte';
	import LookPicker from './LookPicker.svelte';

	interface Props {
		bot: BotDetail;
		models?: ModelOption[];
		servers?: ServerOption[];
		/** this week's usage (api.botUsage); the chip is left out when absent or empty */
		usage?: BotUsage | null;
		onsave?: (bot: BotDetail) => void;
		onarchive?: () => void;
		onshare?: () => void;
		/** ISO time the bot was last saved; shows "Last updated …" above the footer buttons */
		updatedAt?: string;
		saving?: boolean;
		error?: string;
		class?: string;
	}
	let {
		bot,
		models = [],
		servers = [],
		usage = null,
		onsave,
		onarchive,
		onshare,
		updatedAt,
		saving = false,
		error = '',
		class: cls = ''
	}: Props = $props();

	const uid = $props.id();
	const ids = {
		identity: `${uid}-identity`,
		brain: `${uid}-brain`,
		memory: `${uid}-memory`,
		safety: `${uid}-safety`,
		spend: `${uid}-spend`,
		name: `${uid}-name`,
		label: `${uid}-label`,
		instr: `${uid}-instr`,
		instrHint: `${uid}-instr-hint`,
		instrCount: `${uid}-instr-count`,
		instrErr: `${uid}-instr-err`,
		look: `${uid}-look`,
		modelLbl: `${uid}-model-lbl`,
		modelVal: `${uid}-model-val`,
		placeLbl: `${uid}-place-lbl`,
		placeVal: `${uid}-place-val`,
		notify: `${uid}-notify`,
		memoryNote: `${uid}-memory-note`,
		reviewerNote: `${uid}-reviewer-note`,
		budget: `${uid}-budget`,
		budgetDesc: `${uid}-budget-desc`
	};

	// ---- draft ----
	let draft = $state<BotDraft>(untrack(() => toDraft(bot)));
	let attempted = $state(false);
	let lookOpen = $state(false);
	// a new bot (or the saved copy coming back from the parent) resets the form
	$effect.pre(() => {
		const b = bot;
		untrack(() => {
			draft = toDraft(b);
			attempted = false;
		});
	});

	const base = $derived(toDraft(bot));
	const dirty = $derived(JSON.stringify(draft) !== JSON.stringify(base));
	const errors = $derived(validate(draft));
	const hasErrors = $derived(Object.keys(errors).length > 0);
	// show a message once the field was changed or a save was tried
	const show = $derived({
		name: attempted || draft.name !== base.name ? errors.name : undefined,
		label: errors.label,
		instructions: errors.instructions,
		budget: attempted || draft.budget !== base.budget ? errors.budget : undefined
	});

	function cancel() {
		draft = toDraft(bot);
		attempted = false;
		lookOpen = false;
	}
	async function save(e?: SubmitEvent) {
		e?.preventDefault();
		if (saving || !dirty) return;
		attempted = true;
		if (hasErrors) {
			await tick();
			const first = errors.name ? ids.name : errors.label ? ids.label : errors.instructions ? ids.instr : ids.budget;
			document.getElementById(first)?.focus();
			return;
		}
		onsave?.(applyDraft(bot, draft));
	}

	// ---- instructions: autosize, min 6 rows ----
	let instrEl = $state<HTMLTextAreaElement | null>(null);
	function fit() {
		const el = instrEl;
		if (!el) return;
		el.style.height = 'auto';
		el.style.height = `${Math.max(el.scrollHeight, 0)}px`;
	}
	$effect(() => {
		void draft.instructions;
		fit();
	});

	// ---- model picker ----
	let modelMenu = $state(false);
	let modelQuery = $state('');
	$effect(() => {
		if (!modelMenu) modelQuery = '';
	});
	const modelList = $derived(models.filter((m) => m.id !== AUTO_MODEL));
	const modelHits = $derived.by(() => {
		const q = modelQuery.trim().toLowerCase();
		if (!q) return modelList;
		return modelList.filter((m) => `${m.label} ${m.id} ${m.hint ?? ''}`.toLowerCase().includes(q));
	});
	const autoHit = $derived(!modelQuery.trim() || 'auto'.includes(modelQuery.trim().toLowerCase()));
	const modelLabel = $derived(
		draft.model === AUTO_MODEL ? 'Auto' : (models.find((m) => m.id === draft.model)?.label ?? draft.model)
	);

	// ---- runs on ----
	let placeMenu = $state(false);
	const placeServer = $derived(servers.find((s) => s.name === draft.placement || s.id === draft.placement));
	const placeLabel = $derived(
		draft.placement === 'Auto' ? 'Auto' : draft.placement === 'Cloud' ? 'Synus cloud' : (placeServer?.name ?? draft.placement)
	);

	// ---- memory / reviewer copy ----
	const MEMORY = [
		{ value: 'shared+private' as const, label: 'Shared + its own' },
		{ value: 'private' as const, label: 'Only its own' }
	];
	const MEMORY_NOTE: Record<BotDetail['memoryPolicy'], string> = {
		'shared+private': 'Reads the team memory all your bots share, and keeps notes of its own.',
		private: 'Keeps its own notes only. It does not read or write the shared team memory.'
	};
	const REVIEWER = [
		{ value: 'off' as const, label: 'Off' },
		{ value: 'review' as const, label: 'Review' },
		{ value: 'strict' as const, label: 'Strict' }
	];
	const REVIEWER_NOTE: Record<BotDetail['reviewer'], string> = {
		off: 'No second check. The bot follows its rules on its own.',
		review: 'A reviewer checks risky actions first and blocks them or asks you when unsure.',
		strict: 'Every risky action waits for the reviewer, and anything unclear comes to you.'
	};

	// ---- spend ----
	const spend = $derived(bot.spendCents ?? 0);
	const budgetCents = $derived.by(() => {
		const b = draft.budget.trim().replace(/^\$/, '');
		return b && !errors.budget ? Math.round(Number(b) * 100) : undefined;
	});
	const pct = $derived(budgetCents ? Math.min(100, (spend / budgetCents) * 100) : 0);
	const spendTone = $derived(!budgetCents ? 'accent' : pct >= 100 ? 'danger' : pct >= 80 ? 'waiting' : 'accent');
	const spendText = $derived(
		budgetCents ? `This month ${money(spend)} of ${money(budgetCents)} budget` : `This month ${money(spend)} · no budget set`
	);

	const usageLine = $derived(usageText(usage));
	const updatedLabel = $derived.by(() => {
		const t = updatedAt ? Date.parse(updatedAt) : NaN;
		if (Number.isNaN(t)) return '';
		return new Date(t).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
	});

	const optionCls =
		'pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover focus-visible:bg-hover focus-visible:outline-none disabled:opacity-40';
	const triggerCls =
		'pressable flex h-10 coarse:h-11 w-full items-center gap-2 rounded-ctl border border-[var(--input-border)] bg-transparent px-3 text-left text-base text-fg hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft';
</script>

<form class="bs flex w-full flex-col text-fg {cls}" data-testid="bot-settings" data-dirty={dirty} onsubmit={save} novalidate>
	<!-- Identity -->
	<section class="bs-sec" aria-labelledby={ids.identity}>
		<div class="bs-head">
			<h3 id={ids.identity} class="text-label">Identity</h3>
			<p class="text-sm text-subtle">How it looks and what it does.</p>
		</div>
		<div class="flex flex-col gap-4">
			<div class="flex items-center gap-4">
				<button
					type="button"
					class="pressable group relative shrink-0 rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg"
					aria-expanded={lookOpen}
					aria-controls={ids.look}
					aria-label="Change look: {draft.look.shape}, colour {draft.look.color}"
					data-testid="bot-settings-avatar"
					onclick={() => (lookOpen = !lookOpen)}
				>
					<BotAvatar look={draft.look} size="lg" label={draft.name || 'Bot'} />
					<span
						class="absolute -bottom-0.5 -right-0.5 flex h-6 w-6 items-center justify-center rounded-full border border-border bg-raised text-muted group-hover:text-fg"
						aria-hidden="true"
					>
						<Icon name="sliders" size={12} />
					</span>
				</button>
				<div class="min-w-0 flex-1">
					<p class="truncate text-base font-medium">{draft.name.trim() || 'Untitled bot'}</p>
					<div class="mt-0.5 flex items-center gap-2">
						{#if draft.label.trim()}<span class="truncate rounded-full bg-raised px-2 text-micro leading-5 text-muted">{draft.label.trim()}</span>{/if}
						<button type="button" class="text-sm coarse:inline-flex coarse:min-h-11 coarse:items-center text-muted underline-offset-2 hover:text-fg hover:underline" onclick={() => (lookOpen = !lookOpen)} aria-expanded={lookOpen} aria-controls={ids.look}>
							{lookOpen ? 'Done' : 'Change look'}
						</button>
					</div>
				</div>
			</div>
			{#if lookOpen}
				<div class="rounded-card border border-border bg-surface p-3" in:fly={{ y: -4, duration: dur(160) }}>
					<LookPicker id={ids.look} bind:look={draft.look} />
				</div>
			{/if}

			<div data-testid="bot-name">
				<Input id={ids.name} label="Name" bind:value={draft.name} error={show.name} required autocomplete="off" placeholder="Atlas, Scout, Ledger…" />
			</div>
			<div data-testid="bot-label">
				<Input
					id={ids.label}
					label="Label (optional)"
					bind:value={draft.label}
					error={show.label}
					hint="A short role shown as a chip by the name."
					placeholder="e.g. Engineering"
					autocomplete="off"
				/>
			</div>

			<div class="flex flex-col gap-1.5" data-testid="bot-instructions">
				<div class="flex items-baseline justify-between gap-2">
					<label for={ids.instr} class="label">Instructions</label>
					<span id={ids.instrCount} class="meta {errors.instructions ? '!text-danger' : ''}" aria-live="off">
						{draft.instructions.length.toLocaleString('en-US')}<span class="sr-only"> of {INSTRUCTIONS_MAX} characters</span><span aria-hidden="true"> / {INSTRUCTIONS_MAX.toLocaleString('en-US')}</span>
					</span>
				</div>
				<textarea
					bind:this={instrEl}
					id={ids.instr}
					rows={6}
					bind:value={draft.instructions}
					oninput={fit}
					spellcheck="true"
					placeholder="You own our release notes. Every Friday, read the merged pull requests and draft notes in plain language…"
					aria-invalid={show.instructions ? 'true' : undefined}
					aria-describedby="{show.instructions ? ids.instrErr + ' ' : ''}{ids.instrHint} {ids.instrCount}"
					class="pressable min-h-[9.5rem] w-full resize-none overflow-hidden rounded-ctl border bg-transparent px-3 py-2.5 text-[16px] leading-relaxed text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-base {show.instructions
						? 'border-danger'
						: 'border-[var(--input-border)]'}"
				></textarea>
				{#if show.instructions}<p class="text-sm text-danger" id={ids.instrErr}>{show.instructions}</p>{/if}
				<p class="text-sm text-subtle" id={ids.instrHint}>
					Write it like a job description: what it owns, what good looks like, when to stop and ask you.
				</p>
			</div>

			<div class="flex items-start justify-between gap-4 rounded-card border border-border px-3 py-3" data-testid="bot-notify">
				<div class="min-w-0">
					<p id={ids.notify} class="text-sm text-fg">Notifications</p>
					<p class="text-sm text-subtle">Tell me when this bot finishes or needs me</p>
				</div>
				<Switch checked={draft.notify} label="Tell me when this bot finishes or needs me" onchange={(v) => (draft.notify = v)} />
			</div>
		</div>
	</section>

	<!-- Brain & place -->
	<section class="bs-sec" aria-labelledby={ids.brain}>
		<div class="bs-head">
			<h3 id={ids.brain} class="text-label">Brain &amp; place</h3>
			<p class="text-sm text-subtle">Which model thinks, and where the work runs.</p>
		</div>
		<div class="flex flex-col gap-4">
			<div class="flex flex-col gap-1.5">
				<span id={ids.modelLbl} class="label">Model</span>
				<div class="bs-menu">
					<Menu bind:open={modelMenu} width="w-full min-w-[16rem]">
						{#snippet trigger({ toggle, controls })}
							<button
								type="button"
								class={triggerCls}
								aria-haspopup="menu"
								aria-expanded={modelMenu}
								aria-controls={modelMenu ? controls : undefined}
								aria-labelledby="{ids.modelLbl} {ids.modelVal}"
								data-testid="bot-model"
								onclick={toggle}
							>
								<Icon name={draft.model === AUTO_MODEL ? 'bolt' : 'cpu'} size={15} class="shrink-0 text-subtle" />
								<span id={ids.modelVal} class="min-w-0 flex-1 truncate">{modelLabel}</span>
								<Icon name="chevron-down" size={16} class="shrink-0 text-subtle" />
							</button>
						{/snippet}
						{#snippet header()}
							<div class="relative">
								<Icon name="search" size={14} class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-subtle" />
								<input
									type="search"
									data-menu-search
									bind:value={modelQuery}
									placeholder="Search models"
									aria-label="Search models"
									autocomplete="off"
									spellcheck="false"
									class="h-8 coarse:h-11 w-full rounded-md border border-border bg-surface pl-8 pr-2 text-[16px] text-fg placeholder:text-subtle focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent md:text-sm"
									data-testid="bot-model-search"
								/>
							</div>
						{/snippet}
						{#snippet children({ close })}
							{#if autoHit}
								<button
									type="button"
									role="menuitemradio"
									aria-checked={draft.model === AUTO_MODEL}
									class="{optionCls} {draft.model === AUTO_MODEL ? 'bg-active' : ''}"
									data-testid="bot-model-option"
									data-value={AUTO_MODEL}
									onclick={() => {
										draft.model = AUTO_MODEL;
										close();
									}}
								>
									<Icon name="bolt" size={14} class="shrink-0 text-subtle" />
									<span class="min-w-0 flex-1">
										<span class="block truncate">Auto</span>
										<span class="block truncate text-xs text-muted">Picks the best model for each step</span>
									</span>
									{#if draft.model === AUTO_MODEL}<Icon name="check" size={14} class="text-accent" />{/if}
								</button>
							{/if}
							{#each modelHits as m (m.id)}
								{@const on = draft.model === m.id}
								<button
									type="button"
									role="menuitemradio"
									aria-checked={on}
									class="{optionCls} {on ? 'bg-active' : ''}"
									data-testid="bot-model-option"
									data-value={m.id}
									title={m.id}
									onclick={() => {
										draft.model = m.id;
										close();
									}}
								>
									<span class="min-w-0 flex-1">
										<span class="block truncate">{m.label}</span>
										{#if m.hint}<span class="block truncate text-xs text-muted">{m.hint}</span>{/if}
									</span>
									{#if on}<Icon name="check" size={14} class="text-accent" />{/if}
								</button>
							{/each}
							{#if !autoHit && !modelHits.length}
								<p class="px-2.5 py-2 text-sm text-muted">No models match your search.</p>
							{/if}
						{/snippet}
					</Menu>
				</div>
			</div>

			<div class="flex flex-col gap-1.5">
				<span id={ids.placeLbl} class="label">Runs on</span>
				<div class="bs-menu">
					<Menu bind:open={placeMenu} width="w-full min-w-[16rem]">
						{#snippet trigger({ toggle, controls })}
							<button
								type="button"
								class={triggerCls}
								aria-haspopup="menu"
								aria-expanded={placeMenu}
								aria-controls={placeMenu ? controls : undefined}
								aria-labelledby="{ids.placeLbl} {ids.placeVal}"
								data-testid="bot-placement"
								onclick={toggle}
							>
								{#if placeServer}
									<span class="h-2 w-2 shrink-0 rounded-full {placeServer.online ? 'bg-done' : 'bg-subtle'}" aria-hidden="true"></span>
								{:else}
									<Icon name={draft.placement === 'Cloud' ? 'globe' : 'bolt'} size={15} class="shrink-0 text-subtle" />
								{/if}
								<span id={ids.placeVal} class="min-w-0 flex-1 truncate">
									{placeLabel}{#if placeServer && !placeServer.online}<span class="text-subtle"> · offline</span>{/if}
								</span>
								<Icon name="chevron-down" size={16} class="shrink-0 text-subtle" />
							</button>
						{/snippet}
						{#snippet children({ close })}
							{@const pick = (v: string) => {
								draft.placement = v;
								close();
							}}
							<button type="button" role="menuitemradio" aria-checked={draft.placement === 'Auto'} class="{optionCls} {draft.placement === 'Auto' ? 'bg-active' : ''}" data-testid="bot-placement-option" data-value="Auto" onclick={() => pick('Auto')}>
								<Icon name="bolt" size={14} class="shrink-0 text-subtle" />
								<span class="min-w-0 flex-1">
									<span class="block truncate">Auto</span>
									<span class="block truncate text-xs text-muted">Best available server, else the cloud</span>
								</span>
								{#if draft.placement === 'Auto'}<Icon name="check" size={14} class="text-accent" />{/if}
							</button>
							<button type="button" role="menuitemradio" aria-checked={draft.placement === 'Cloud'} class="{optionCls} {draft.placement === 'Cloud' ? 'bg-active' : ''}" data-testid="bot-placement-option" data-value="Cloud" onclick={() => pick('Cloud')}>
								<Icon name="globe" size={14} class="shrink-0 text-subtle" />
								<span class="min-w-0 flex-1">
									<span class="block truncate">Synus cloud</span>
									<span class="block truncate text-xs text-muted">No server needed</span>
								</span>
								{#if draft.placement === 'Cloud'}<Icon name="check" size={14} class="text-accent" />{/if}
							</button>
							{#if servers.length}<p class="meta px-2.5 pb-1 pt-2">Your servers</p>{/if}
							{#each servers as s (s.id)}
								{@const on = placeServer?.id === s.id}
								<button type="button" role="menuitemradio" aria-checked={on} class="{optionCls} {on ? 'bg-active' : ''}" data-testid="bot-placement-option" data-value={s.name} onclick={() => pick(s.name)}>
									<span class="h-2 w-2 shrink-0 rounded-full {s.online ? 'bg-done' : 'bg-subtle'}" aria-hidden="true"></span>
									<span class="min-w-0 flex-1 truncate">{s.name}</span>
									<span class="text-xs text-subtle">{s.online ? 'Online' : 'Offline'}</span>
									{#if on}<Icon name="check" size={14} class="text-accent" />{/if}
								</button>
							{/each}
						{/snippet}
					</Menu>
				</div>
				{#if placeServer && !placeServer.online}
					<p class="text-sm text-waiting">This server is offline. Work waits until it is back.</p>
				{/if}
			</div>
		</div>
	</section>

	<!-- Memory -->
	<section class="bs-sec" aria-labelledby={ids.memory}>
		<div class="bs-head">
			<h3 id={ids.memory} class="text-label">Memory</h3>
			<p class="text-sm text-subtle">What it remembers between chats.</p>
		</div>
		<div class="flex flex-col gap-2" data-testid="bot-memory">
			<Segmented label="Memory" options={MEMORY} bind:value={draft.memoryPolicy} size="sm" />
			<p id={ids.memoryNote} class="text-sm text-muted">{MEMORY_NOTE[draft.memoryPolicy]}</p>
		</div>
	</section>

	<!-- Safety -->
	<section class="bs-sec" aria-labelledby={ids.safety}>
		<div class="bs-head">
			<h3 id={ids.safety} class="text-label">Safety</h3>
			<p class="text-sm text-subtle">Plain-language rules it must follow.</p>
		</div>
		<div class="flex flex-col gap-4">
			<div data-testid="bot-rules">
				<Textarea
					label="Rules"
					bind:value={draft.rules}
					rows={3}
					spellcheck
					placeholder="Never email anyone outside example.com. Ask before spending money."
					hint="Write them the way you would tell a new hire."
				/>
			</div>
			<ChipInput
				label="Allow list"
				hint="Sites, apps or actions it may use without asking. Press Enter to add."
				placeholder="e.g. github.com"
				bind:values={draft.allow}
				testid="bot-allow"
			/>
			<ChipInput
				label="Block list"
				hint="Things it must never touch."
				placeholder="e.g. production database"
				bind:values={draft.block}
				tone="danger"
				testid="bot-block"
			/>
			<div class="flex flex-col gap-2" data-testid="bot-reviewer">
				<span class="label" aria-hidden="true">Reviewer</span>
				<Segmented label="Reviewer" options={REVIEWER} bind:value={draft.reviewer} size="sm" />
				<p id={ids.reviewerNote} class="text-sm text-muted">{REVIEWER_NOTE[draft.reviewer]}</p>
				<p class="text-sm text-subtle">
					{draft.reviewer === 'off' ? 'Turning it on' : 'It'} costs one extra model call per risky action.
				</p>
			</div>
		</div>
	</section>

	<!-- Spend -->
	<section class="bs-sec" aria-labelledby={ids.spend}>
		<div class="bs-head">
			<h3 id={ids.spend} class="text-label">Spend</h3>
			<p class="text-sm text-subtle">Model cost for this bot.</p>
		</div>
		<div class="flex flex-col gap-4">
			<div class="flex flex-col gap-2 rounded-card border border-border bg-surface px-3 py-2.5" data-testid="bot-spend" data-tone={spendTone}>
				<p class="text-sm text-fg-2 tabular-nums">{spendText}</p>
				{#if usageLine}
					<p class="text-meta text-subtle tabular-nums" data-testid="bot-usage">{usageLine}</p>
				{/if}
				{#if budgetCents}
					<div
						class="h-1 w-full overflow-hidden rounded-full bg-raised"
						role="meter"
						aria-label="Budget used this month"
						aria-valuemin={0}
						aria-valuemax={100}
						aria-valuenow={Math.round(pct)}
						aria-valuetext="{Math.round(pct)}% of budget"
					>
						<div
							class="h-full rounded-full transition-[width] duration-slow ease-out {spendTone === 'danger'
								? 'bg-danger'
								: spendTone === 'waiting'
									? 'bg-waiting'
									: 'bg-accent'}"
							style="width:{pct}%"
						></div>
					</div>
				{/if}
			</div>
			<div class="flex flex-col gap-1.5" data-testid="bot-budget">
				<label for={ids.budget} class="label">Monthly budget</label>
				<div class="relative w-full max-w-[12rem]">
					<span class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-subtle" aria-hidden="true">$</span>
					<input
						id={ids.budget}
						type="text"
						inputmode="decimal"
						bind:value={draft.budget}
						placeholder="No limit"
						autocomplete="off"
						aria-invalid={show.budget ? 'true' : undefined}
						aria-describedby={ids.budgetDesc}
						class="pressable h-10 coarse:h-11 w-full rounded-ctl border bg-transparent pl-7 pr-3 text-[16px] tabular-nums text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft md:text-base {show.budget
							? 'border-danger'
							: 'border-[var(--input-border)]'}"
					/>
				</div>
				<p id={ids.budgetDesc} class="text-sm {show.budget ? 'text-danger' : 'text-subtle'}">
					{show.budget ?? 'The bot pauses and asks you when it reaches this. Leave empty for no limit.'}
				</p>
			</div>
		</div>
	</section>

	<!-- Footer -->
	{#if updatedLabel}
		<p class="px-4 pt-4 text-meta text-subtle" data-testid="bot-updated">Last updated {updatedLabel}</p>
	{/if}
	<div class="flex flex-wrap items-center gap-2 px-4 py-4 {updatedLabel ? '' : 'border-t border-border'}">
		<span class="contents" data-testid="bot-share">
			<Button variant="secondary" size="sm" onclick={() => onshare?.()}>
				<Icon name="link" size={14} /> Share as template
			</Button>
		</span>
		<button
			type="button"
			class="pressable ml-auto inline-flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-3.5 text-sm font-medium text-danger hover:bg-danger-soft focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
			data-testid="bot-archive"
			onclick={() => onarchive?.()}
		>
			<Icon name="archive" size={14} /> Archive bot
		</button>
	</div>

	{#if error && !dirty}
		<p class="mx-4 mb-4 rounded-card bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="bot-error">{error}</p>
	{/if}

	{#if dirty}
		<div
			class="sticky bottom-0 z-sticky border-t border-border bg-bg/95 px-4 py-3 backdrop-blur"
			data-testid="bot-save-bar"
			in:fly={{ y: 8, duration: dur(160) }}
		>
			{#if error}
				<p class="mb-2 text-sm text-danger" role="alert" data-testid="bot-error">{error}</p>
			{:else if attempted && hasErrors}
				<p class="mb-2 text-sm text-danger" role="alert">Fix the highlighted fields to save.</p>
			{/if}
			<div class="flex items-center gap-2">
				<p class="min-w-0 flex-1 truncate text-sm text-muted">Unsaved changes</p>
				<Button variant="ghost" size="sm" disabled={saving} onclick={cancel}>Cancel</Button>
				<Button variant="primary" size="sm" type="submit" loading={saving}>{saving ? 'Saving…' : 'Save'}</Button>
			</div>
		</div>
	{/if}
</form>

<style>
	.bs {
		container-type: inline-size;
	}
	.bs-sec {
		display: grid;
		gap: var(--sp-4);
		padding: var(--sp-5) var(--sp-4);
		border-bottom: 1px solid var(--border);
	}
	.bs-head {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	/* Menu's root is inline-block: make the picker trigger fill the column */
	.bs-menu > :global(div) {
		display: block;
		width: 100%;
	}
	@container (min-width: 640px) {
		.bs-sec {
			grid-template-columns: 11rem minmax(0, 1fr);
			gap: var(--sp-6);
			padding: var(--sp-6) var(--sp-5);
		}
	}
</style>
