<script lang="ts">
	// Kit: BotSettings (right-panel bot settings) and LookPicker. Sample data only; Save fakes a round trip.
	import BotSettings from '$lib/components/bots/settings/BotSettings.svelte';
	import LookPicker from '$lib/components/bots/settings/LookPicker.svelte';
	import type { BotDetail, BotLook } from '$lib/bots/types';

	const models = [
		{ id: 'auto', label: 'Auto' },
		{ id: 'claude-sonnet', label: 'Claude Sonnet', hint: 'Anthropic' },
		{ id: 'claude-opus', label: 'Claude Opus', hint: 'Anthropic' },
		{ id: 'gpt-5', label: 'GPT-5', hint: 'OpenAI' },
		{ id: 'gemini-pro', label: 'Gemini Pro', hint: 'Google' },
		{ id: 'deepseek-v3', label: 'DeepSeek V3', hint: 'DeepSeek' }
	];
	const servers = [
		{ id: 'n1', name: 'first vps', online: true },
		{ id: 'n2', name: 'build box', online: true },
		{ id: 'n3', name: 'home nas', online: false }
	];
	const sample: BotDetail = {
		id: 'b1',
		name: 'Atlas',
		label: 'Engineering',
		look: { shape: 'hex', color: 6 },
		status: 'idle',
		instructions:
			'You own our release notes. Every Friday, read the pull requests merged that week and draft notes in plain language.\n\nGood looks like: short, grouped by area, no internal jargon.\n\nStop and ask me before posting anywhere public.',
		notify: true,
		memoryPolicy: 'shared+private',
		reviewer: 'review',
		rules: 'Never email anyone outside example.com. Ask before spending money.',
		allow: ['github.com', 'linear.app'],
		block: ['production database'],
		model: 'claude-sonnet',
		placement: 'first vps',
		spendCents: 420,
		budgetCents: 2000
	};

	let panelBot = $state<BotDetail>({ ...sample });
	let panelSaving = $state(false);
	let wideBot = $state<BotDetail>({ ...sample, look: { shape: 'petal', color: 4 }, name: 'Ledger', label: 'Finance', spendCents: 1720, reviewer: 'strict', placement: 'Cloud' });
	let wideSaving = $state(false);
	let lastAction = $state('');

	function fakeSave(set: (b: BotDetail) => void, busy: (v: boolean) => void) {
		return (b: BotDetail) => {
			busy(true);
			setTimeout(() => {
				set(b);
				busy(false);
				lastAction = `Saved ${b.name}`;
			}, 900);
		};
	}

	let look = $state<BotLook>({ shape: 'spark', color: 1 });
	const overBudget: BotDetail = { ...sample, id: 'b3', name: 'Scout', label: 'Research', look: { shape: 'ring', color: 8 }, spendCents: 2150, budgetCents: 2000, instructions: '', allow: [], block: [] };
	const nearBudget: BotDetail = { ...sample, id: 'b4', name: 'Pixel', label: undefined, look: { shape: 'blob', color: 3 }, spendCents: 1700, budgetCents: 2000, placement: 'home nas', reviewer: 'off' };
	const nope = () => (lastAction = 'clicked');
</script>

<div class="flex flex-col gap-10">
	<p class="text-sm text-muted" aria-live="polite">Last action: {lastAction || 'none'}</p>

	<div class="flex flex-wrap items-start gap-8">
		<div>
			<h3 class="meta mb-2">Panel · 360px (scrolls; Save bar sticks when dirty)</h3>
			<div class="h-[640px] w-panel overflow-y-auto rounded-card border border-border bg-bg">
				<BotSettings
					bot={panelBot}
					{models}
					{servers}
					saving={panelSaving}
					onsave={fakeSave((b) => (panelBot = b), (v) => (panelSaving = v))}
					onshare={() => (lastAction = 'Share as template')}
					onarchive={() => (lastAction = 'Archive bot')}
				/>
			</div>
		</div>

		<div>
			<h3 class="meta mb-2">LookPicker alone</h3>
			<div class="w-[320px] rounded-card border border-border bg-surface p-4">
				<LookPicker bind:look />
				<p class="meta mt-3">{look.shape} · {look.color}</p>
			</div>
		</div>
	</div>

	<div>
		<h3 class="meta mb-2">Wide · ~720px (two columns from 640px)</h3>
		<div class="h-[640px] w-full max-w-[720px] overflow-y-auto rounded-card border border-border bg-bg">
			<BotSettings
				bot={wideBot}
				{models}
				{servers}
				saving={wideSaving}
				onsave={fakeSave((b) => (wideBot = b), (v) => (wideSaving = v))}
				onshare={nope}
				onarchive={nope}
			/>
		</div>
	</div>

	<div class="flex flex-wrap items-start gap-8">
		<div>
			<h3 class="meta mb-2">Error (save failed) · over budget</h3>
			<div class="h-[480px] w-panel overflow-y-auto rounded-card border border-border bg-bg">
				<BotSettings bot={overBudget} {models} {servers} error="Could not save. The hub did not answer; try again." onshare={nope} onarchive={nope} />
			</div>
		</div>
		<div>
			<h3 class="meta mb-2">Saving (press Save after an edit) · near budget · offline server</h3>
			<div class="h-[480px] w-panel overflow-y-auto rounded-card border border-border bg-bg">
				<BotSettings bot={nearBudget} {models} {servers} saving onshare={nope} onarchive={nope} />
			</div>
		</div>
		<div>
			<h3 class="meta mb-2">No models or servers passed</h3>
			<div class="h-[480px] w-panel overflow-y-auto rounded-card border border-border bg-bg">
				<BotSettings bot={{ ...sample, id: 'b5', model: undefined, placement: undefined, budgetCents: undefined }} onshare={nope} onarchive={nope} />
			</div>
		</div>
	</div>
</div>
