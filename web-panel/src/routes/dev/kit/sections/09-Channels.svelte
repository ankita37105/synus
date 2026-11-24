<script lang="ts">
	// Kit: ChannelHeader (wide + phone) and ChannelMembers (below cap, at cap, add picker open). Sample data only.
	import type { BotSummary, ChannelSummary } from '$lib/bots/types';
	import ChannelHeader from '$lib/components/channels/ChannelHeader.svelte';
	import ChannelMembers from '$lib/components/channels/ChannelMembers.svelte';
	import Icon from '$lib/components/Icon.svelte';

	const bots: BotSummary[] = [
		{ id: 'pm', name: 'Projects Manager', label: 'Planning', look: { shape: 'hex', color: 1 }, status: 'idle' },
		{ id: 'eng', name: 'Build Engineer', label: 'Engineering', look: { shape: 'square', color: 6 }, status: 'running' },
		{ id: 'qa', name: 'Test Pilot', label: 'QA', look: { shape: 'diamond', color: 4 }, status: 'idle' },
		{ id: 'copy', name: 'Copy Desk', label: 'Marketing', look: { shape: 'petal', color: 8 }, status: 'waiting' },
		{ id: 'ops', name: 'Night Shift', label: 'Ops', look: { shape: 'ring', color: 5 }, status: 'idle' },
		{ id: 'data', name: 'Numbers', label: 'Analytics', look: { shape: 'blob', color: 3 }, status: 'idle' },
		{ id: 'res', name: 'Research Desk', label: 'Research', look: { shape: 'spark', color: 7 }, status: 'idle' },
		{ id: 'fin', name: 'Ledger', label: 'Finance', look: { shape: 'orb', color: 9 }, status: 'error' }
	];

	const channel: ChannelSummary = { id: 'c1', name: 'Launch week', members: bots.slice(0, 4) };

	// interactive: below the cap
	let members = $state<BotSummary[]>(bots.slice(0, 4));
	let lead = $state<string | null>('pm');
	// at the cap (static)
	const full = bots.slice(0, 6);
	let pickerOpen = $state(false);
	let log = $state('');

	const iconBtn =
		'pressable inline-grid h-9 w-9 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring';
</script>

{#snippet actions()}
	<button type="button" class={iconBtn} aria-label="Show members" aria-pressed="true"><Icon name="users" size={17} /></button>
	<button type="button" class={iconBtn} aria-label="Channel settings"><Icon name="sliders" size={17} /></button>
{/snippet}

<div class="flex flex-col gap-8">
	<div class="flex flex-col gap-2">
		<h3 class="meta">ChannelHeader · wide, with lead</h3>
		<div class="overflow-hidden rounded-card border border-border">
			<ChannelHeader
				channel={{ ...channel, members }}
				leadId={lead}
				{actions}
				ontitleclick={() => (log = 'title clicked: open members')}
			/>
		</div>
		<h3 class="meta mt-2">ChannelHeader · six bots, no lead</h3>
		<div class="overflow-hidden rounded-card border border-border">
			<ChannelHeader channel={{ id: 'c2', name: 'Growth room', members: full }} {actions} />
		</div>
	</div>

	<div class="flex flex-col gap-2">
		<h3 class="meta">ChannelHeader · phone (375px)</h3>
		<div class="w-[375px] max-w-full overflow-hidden rounded-card border border-border">
			<ChannelHeader channel={{ ...channel, members }} leadId={lead} compact {actions}>
				{#snippet back()}
					<button type="button" class={iconBtn} aria-label="Back to chats">
						<Icon name="chevron-right" size={18} class="rotate-180" />
					</button>
				{/snippet}
			</ChannelHeader>
		</div>
	</div>

	<div class="grid gap-6 md:grid-cols-3">
		<div class="flex flex-col gap-2">
			<h3 class="meta">ChannelMembers · below cap (interactive)</h3>
			<div class="w-full max-w-panel rounded-card border border-border bg-panel p-3">
				<ChannelMembers
					{members}
					bench={bots}
					leadId={lead}
					onadd={(b) => {
						members = [...members, b];
						log = `added ${b.name}`;
					}}
					onremove={(b) => {
						members = members.filter((m) => m.id !== b.id);
						if (lead === b.id) lead = members[0]?.id ?? null;
						log = `removed ${b.name}`;
					}}
					onsetlead={(b) => {
						lead = b.id;
						log = `${b.name} is now the lead`;
					}}
				/>
			</div>
			<p class="meta" aria-live="polite">{log || 'Try Add member or a row menu.'}</p>
		</div>
		<div class="flex flex-col gap-2">
			<h3 class="meta">ChannelMembers · at cap</h3>
			<div class="w-full max-w-panel rounded-card border border-border bg-panel p-3">
				<ChannelMembers members={full} bench={bots} leadId="eng" />
			</div>
		</div>
		<div class="flex flex-col gap-2">
			<h3 class="meta">ChannelMembers · add picker open</h3>
			<div class="min-h-[420px] w-full max-w-panel rounded-card border border-border bg-panel p-3">
				<ChannelMembers members={bots.slice(0, 2)} bench={bots} leadId="pm" bind:pickerOpen />
				<button type="button" class="chip mt-3" onclick={() => (pickerOpen = true)}>Open picker</button>
			</div>
		</div>
	</div>
</div>
