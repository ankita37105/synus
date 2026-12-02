<script lang="ts" module>
	import type { BotDetail } from '$lib/bots/types';
	import type { BotRules } from '$lib/api/types';

	/** the bot with the hub's rules, allow/block lists and reviewer laid over it */
	export function withRules(bot: BotDetail, r: BotRules | null): BotDetail {
		return r ? { ...bot, rules: r.rules, allow: [...r.allow], block: [...r.block], reviewer: r.reviewer } : bot;
	}
	export function rulesOf(b: BotDetail): BotRules {
		return { rules: b.rules ?? '', allow: [...(b.allow ?? [])], block: [...(b.block ?? [])], reviewer: b.reviewer ?? 'off' };
	}
	export function sameRules(a: BotRules, b: BotRules): boolean {
		return JSON.stringify(a) === JSON.stringify(b);
	}
	/** the bot without the four fields that live on /api/bots/{id}/rules */
	function others(b: BotDetail): string {
		const { rules: _r, allow: _a, block: _b, reviewer: _v, ...rest } = b;
		return JSON.stringify(rest);
	}
	export function otherFieldsChanged(a: BotDetail, b: BotDetail): boolean {
		return others(a) !== others(b);
	}
</script>

<script lang="ts">
	// A bot's whole settings tab: BotSettings (identity, model, memory, safety, spend) with its
	// rules, allow / block lists and reviewer stored through /api/bots/{id}/rules, then the bot's
	// connector access and the Reviewed list. Everything BotSettings edits that is not a rule still
	// goes to `onsave` (the shell PATCHes the bot there). One Save does both.
	import { untrack } from 'svelte';
	import { api, errMessage, validateRules } from '$lib/api';
	import BotSettings, { applyDraft, toDraft, type ModelOption, type ServerOption } from '$lib/components/bots/settings/BotSettings.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import BotConnectorAccess from './BotConnectorAccess.svelte';
	import BotReviewed from './BotReviewed.svelte';

	interface Props {
		bot: BotDetail;
		models?: ModelOption[];
		servers?: ServerOption[];
		/** called with the whole bot when something other than the rules changed */
		onsave?: (bot: BotDetail) => void | Promise<void>;
		onarchive?: () => void;
		onshare?: () => void;
		/** the parent's own save is running */
		saving?: boolean;
		/** the parent's own save error */
		error?: string;
		/** replace the hub calls (design kit, tests) */
		loadRules?: (botId: string) => Promise<BotRules>;
		saveRules?: (botId: string, r: BotRules) => Promise<BotRules>;
		showConnectors?: boolean;
		showReviewed?: boolean;
		class?: string;
	}
	let {
		bot,
		models = [],
		servers = [],
		onsave,
		onarchive,
		onshare,
		saving = false,
		error = '',
		loadRules = (id) => api.botRules(id),
		saveRules = (id, r) => api.saveBotRules(id, r),
		showConnectors = true,
		showReviewed = true,
		class: cls = ''
	}: Props = $props();

	let rules = $state<BotRules | null>(null);
	let ready = $state(false);
	let loadError = $state('');
	let savingRules = $state(false);
	let saveError = $state('');
	let seq = 0;

	$effect(() => {
		const id = bot.id;
		const fn = loadRules;
		untrack(() => void load(id, fn));
	});
	async function load(id: string, fn: typeof loadRules) {
		const mine = ++seq;
		ready = false;
		rules = null;
		loadError = '';
		saveError = '';
		try {
			const r = await fn(id);
			if (mine !== seq) return;
			rules = r;
		} catch (e) {
			if (mine !== seq) return;
			loadError = `Could not load the rules. ${errMessage(e)}`;
		}
		ready = true;
	}

	const merged = $derived(withRules(bot, rules));

	async function save(next: BotDetail) {
		saveError = '';
		const nextRules = rulesOf(next);
		// without loaded rules, only an actual edit is sent (never a blind overwrite)
		if (!sameRules(nextRules, rules ?? rulesOf(bot))) {
			const bad = validateRules(nextRules);
			if (bad) {
				saveError = bad;
				return;
			}
			savingRules = true;
			try {
				rules = await saveRules(bot.id, nextRules);
			} catch (e) {
				saveError = errMessage(e);
				return;
			} finally {
				savingRules = false;
			}
		}
		// compare with the untouched form's own output, so BotSettings' normalising (defaults) is not a change
		if (onsave && otherFieldsChanged(next, applyDraft(merged, toDraft(merged)))) await onsave(next);
	}
</script>

<div class="flex w-full flex-col {cls}" data-testid="bot-controls-panel">
	{#if !ready}
		<div class="flex justify-center py-10"><Spinner /></div>
	{:else}
		{#if loadError}
			<p class="mx-4 mt-4 rounded-card bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="bot-rules-load-error">{loadError}</p>
		{/if}
		<BotSettings
			bot={merged}
			{models}
			{servers}
			saving={saving || savingRules}
			error={saveError || error}
			onsave={save}
			{onarchive}
			{onshare}
			updatedAt={bot.updatedAt}
		/>
	{/if}
	{#if showConnectors || showReviewed}
		<div class="flex flex-col gap-8 px-4 py-5">
			{#if showConnectors}<BotConnectorAccess botId={bot.id} />{/if}
			{#if showReviewed}<BotReviewed botId={bot.id} />{/if}
		</div>
	{/if}
</div>
