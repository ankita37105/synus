<script lang="ts">
	// Kit: RightPanel + PanelSection + PanelEmpty. A docked panel in a fake 3-column frame
	// (tabs, drill-in back, collapse), the wide preview mode, and the bottom sheet in a 375px frame.
	// Sample data only.
	import RightPanel from '$lib/components/shell/RightPanel.svelte';
	import PanelSection from '$lib/components/shell/PanelSection.svelte';
	import PanelEmpty from '$lib/components/shell/PanelEmpty.svelte';
	import type { PanelTab } from '$lib/components/shell/panel';
	import Icon from '$lib/components/Icon.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Textarea from '$lib/components/Textarea.svelte';

	interface Routine {
		id: string;
		name: string;
		when: string;
		instruction: string;
		active: boolean;
		runs: string[];
	}

	const routines: Routine[] = $state([
		{ id: 'r1', name: 'Weekly spend report', when: 'Every Friday at 10:00 AM', instruction: 'Pull ad spend for the week, compare with last week, flag anything that doubled.', active: true, runs: ['Fri 21 Nov, 10:00', 'Fri 14 Nov, 10:00', 'Fri 7 Nov, 10:01'] },
		{ id: 'r2', name: 'Inbox triage', when: 'Weekdays at 9:00 AM', instruction: 'Sort new support mail, draft replies for the easy ones, ping me only for P0s.', active: true, runs: ['Mon 24 Nov, 09:00', 'Fri 21 Nov, 09:00'] },
		{ id: 'r3', name: 'Uptime check', when: 'Every day at 9:15 AM, 1:15 PM and 5:15 PM', instruction: 'Hit the health endpoints and post only if one fails.', active: false, runs: [] }
	]);
	const threads = [
		{ id: 't1', title: 'Fix the flaky login test', at: '2m' },
		{ id: 't2', title: 'Q4 churn numbers', at: '1h' },
		{ id: 't3', title: 'Draft the launch post', at: 'Yesterday' }
	];
	const helpers = [
		{ id: 'h1', name: 'Researcher', state: 'Working', tone: 'text-running' },
		{ id: 'h2', name: 'Writer', state: 'Needs you', tone: 'text-waiting' },
		{ id: 'h3', name: 'Checker', state: 'Done', tone: 'text-done' }
	];

	const tabs: PanelTab[] = $derived([
		{ id: 'routines', label: 'Routines', icon: 'clock', count: routines.length },
		{ id: 'threads', label: 'Threads', icon: 'chat', count: threads.length },
		{ id: 'helpers', label: 'Helpers', icon: 'users', count: helpers.length },
		{ id: 'files', label: 'Files', icon: 'folder' },
		{ id: 'settings', label: 'Settings', icon: 'sliders' }
	]);

	// docked demo
	let active = $state('routines');
	let open = $state(true);
	let editing = $state<string | null>(null);
	const editingRoutine = $derived(routines.find((r) => r.id === editing));
	let note = $state('');

	// sheet demo
	let sheetOpen = $state(false);
	let sheetActive = $state('threads');
	let sheetEditing = $state<string | null>(null);
	const sheetRoutine = $derived(routines.find((r) => r.id === sheetEditing));

	// wide demo
	let wideOpen = $state(true);
</script>

{#snippet routineRow(r: Routine, onpick: (id: string) => void)}
	<button
		type="button"
		class="pressable flex w-full items-center gap-3 rounded-card px-2 py-2 text-left hover:bg-hover"
		onclick={() => onpick(r.id)}
	>
		<span class="grid h-8 w-8 shrink-0 place-items-center rounded-full {r.active ? 'bg-done-soft text-done' : 'bg-surface text-subtle'}">
			<Icon name="clock" size={15} />
		</span>
		<span class="min-w-0 flex-1">
			<span class="block truncate text-sm font-medium text-fg">{r.name}</span>
			<span class="block truncate text-meta text-subtle">{r.active ? r.when : `Paused · ${r.when}`}</span>
		</span>
		<Icon name="chevron-right" size={14} class="text-subtle" />
	</button>
{/snippet}

{#snippet editor(r: Routine)}
	<div class="flex flex-col gap-4 px-4 py-4">
		<div class="flex items-center gap-2">
			<label class="flex flex-1 items-center gap-2 text-sm text-fg-2">
				<input type="checkbox" bind:checked={r.active} class="h-4 w-4 accent-[var(--accent)]" />
				Active
			</label>
			<Button variant="ghost" size="sm">Delete</Button>
			<Button variant="primary" size="sm">Test run</Button>
		</div>
		<Input label="Name" bind:value={r.name} />
		<Textarea label="Instruction" rows={4} bind:value={r.instruction} />
		<div class="flex flex-col gap-1">
			<p class="text-sm font-medium text-fg-2">When to run</p>
			<p class="rounded-ctl border border-border px-3 py-2 text-sm text-fg">{r.when}</p>
			<button type="button" class="chip self-start"><Icon name="plus" size={13} /> Add another</button>
		</div>
	</div>
	<PanelSection title="Run history" meta={r.runs.length ? String(r.runs.length) : undefined}>
		{#each r.runs as run (run)}
			<div class="flex items-center gap-2 px-2 py-1.5 text-sm text-fg-2">
				<Icon name="check" size={14} class="text-done" /><span class="tabular-nums">{run}</span>
			</div>
		{:else}
			<PanelEmpty icon="clock" line="No runs yet" hint="Use Test run to try it now." />
		{/each}
	</PanelSection>
{/snippet}

{#snippet content(tab: PanelTab, pick: (id: string) => void)}
	{#if tab.id === 'routines'}
		<PanelSection title="Routines" onadd={() => (note = 'Add routine clicked')} addLabel="Add routine">
			{#each routines as r (r.id)}{@render routineRow(r, pick)}{/each}
		</PanelSection>
	{:else if tab.id === 'threads'}
		<PanelSection title="Threads" meta="3">
			{#each threads as t (t.id)}
				<button type="button" class="pressable flex w-full items-center gap-2 rounded-card px-2 py-2 text-left hover:bg-hover">
					<Icon name="chat" size={14} class="text-subtle" />
					<span class="min-w-0 flex-1 truncate text-sm text-fg">{t.title}</span>
					<span class="text-micro text-subtle">{t.at}</span>
				</button>
			{/each}
		</PanelSection>
	{:else if tab.id === 'helpers'}
		<PanelSection title="Helpers" onadd={() => (note = 'Add helper clicked')} addLabel="Add helper">
			{#each helpers as h (h.id)}
				<div class="flex items-center gap-3 rounded-card px-2 py-2">
					<span class="grid h-7 w-7 place-items-center rounded-full bg-raised text-muted"><Icon name="bot" size={14} /></span>
					<span class="min-w-0 flex-1 truncate text-sm text-fg">{h.name}</span>
					<span class="text-meta {h.tone}">{h.state}</span>
				</div>
			{/each}
		</PanelSection>
	{:else if tab.id === 'files'}
		<PanelEmpty icon="folder" line="No files yet" hint="Files the bot makes in this chat show here." action={{ label: 'Upload a file', onclick: () => (note = 'Upload clicked') }} />
	{:else}
		<PanelSection title="Settings">
			<div class="flex flex-col gap-3 px-2">
				<Input label="Name" value="Gus" />
				<Textarea label="Description" rows={3} value="Keeps the servers healthy and tells me only when something breaks." />
			</div>
		</PanelSection>
	{/if}
{/snippet}

<div class="flex flex-col gap-10">
	<!-- 1. docked, tabs + drill-in -->
	<div class="flex flex-col gap-2">
		<p class="meta">Docked (≥1024px): tabs, counts, gear, » to hide. Click a routine to drill in; ‹ or Escape goes back.</p>
		<div class="relative flex h-[560px] overflow-hidden rounded-card border border-border bg-bg" data-testid="kit-rp-frame">
			<div class="w-[180px] shrink-0 border-r border-border bg-sidebar p-3">
				<div class="mb-3 h-6 w-24 rounded-sm bg-raised"></div>
				{#each [1, 2, 3, 4, 5] as i (i)}<div class="mb-2 h-8 rounded-ctl bg-hover"></div>{/each}
			</div>
			<div class="flex min-w-0 flex-1 flex-col gap-3 p-4">
				<div class="flex items-center gap-2">
					<div class="h-6 w-32 rounded-sm bg-raised"></div>
					<span class="flex-1"></span>
					{#if !open}<button type="button" class="chip" onclick={() => (open = true)} data-testid="kit-rp-show">Show panel</button>{/if}
				</div>
				<div class="h-16 w-3/4 rounded-card bg-surface"></div>
				<div class="ml-auto h-10 w-1/2 rounded-card bg-raised"></div>
				<div class="h-24 w-4/5 rounded-card bg-surface"></div>
				<span class="flex-1"></span>
				<div class="h-12 rounded-island bg-surface"></div>
				{#if note}<p class="meta" role="status">{note}</p>{/if}
			</div>
			<RightPanel
				{tabs}
				bind:active
				bind:open
				mode="docked"
				title="Gus"
				back={editingRoutine ? { label: 'Routine', onback: () => (editing = null) } : undefined}
				onsettings={() => { editing = null; active = 'settings'; }}
			>
				{#snippet panel(tab)}
					{#if editingRoutine}
						{@render editor(editingRoutine)}
					{:else}
						{@render content(tab, (id) => (editing = id))}
					{/if}
				{/snippet}
				{#snippet actions()}
					<button type="button" class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="Open the bot's screen" title="Bot's screen">
						<Icon name="monitor" size={15} />
					</button>
				{/snippet}
			</RightPanel>
		</div>
	</div>

	<!-- 2. static drill-in state -->
	<div class="flex flex-col gap-2">
		<p class="meta">Drill-in state: ‹ back header replaces the tabs.</p>
		<div class="relative flex h-[480px] justify-end overflow-hidden rounded-card border border-border bg-bg">
			<RightPanel mode="docked" back={{ label: 'Routine', onback: () => {} }} title="Routine">
				{@render editor(routines[0])}
			</RightPanel>
		</div>
	</div>

	<!-- 3. wide preview -->
	<div class="flex flex-col gap-2">
		<p class="meta">Wide (min(50%, 56rem)) for previews: a title instead of tabs, custom actions.</p>
		<div class="relative flex h-[420px] overflow-hidden rounded-card border border-border bg-bg">
			<div class="flex min-w-0 flex-1 flex-col gap-3 p-4">
				<div class="h-16 w-3/4 rounded-card bg-surface"></div>
				<div class="h-24 w-4/5 rounded-card bg-surface"></div>
				{#if !wideOpen}<button type="button" class="chip self-start" onclick={() => (wideOpen = true)}>Open preview</button>{/if}
			</div>
			<RightPanel mode="docked" wide bind:open={wideOpen} title="landing.html">
				{#snippet actions()}
					<button type="button" class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="Open in new tab" title="Open in new tab"><Icon name="external" size={15} /></button>
					<button type="button" class="pressable grid h-8 w-8 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg" aria-label="Download" title="Download"><Icon name="download" size={15} /></button>
				{/snippet}
				<div class="flex h-full flex-col bg-surface p-4">
					<div class="flex flex-1 flex-col gap-3 rounded-card border border-border bg-bg p-5">
						<div class="h-6 w-1/3 rounded-sm bg-raised"></div>
						<div class="h-3 w-2/3 rounded-sm bg-hover"></div>
						<div class="h-3 w-1/2 rounded-sm bg-hover"></div>
						<div class="mt-2 h-28 rounded-card bg-surface"></div>
					</div>
				</div>
			</RightPanel>
		</div>
	</div>

	<!-- 4. sheet in a phone frame -->
	<div class="flex flex-col gap-2">
		<p class="meta">Under 1024px: bottom sheet over the overlay. Drag the handle down, tap the overlay or press Escape to close.</p>
		<div class="relative mx-auto h-[720px] w-[375px] overflow-hidden rounded-island border border-border-strong bg-bg" data-testid="kit-rp-phone">
			<div class="flex flex-col gap-3 p-4">
				<div class="flex items-center gap-2">
					<div class="h-8 w-8 rounded-full bg-raised"></div>
					<div class="h-5 w-24 rounded-sm bg-raised"></div>
					<span class="flex-1"></span>
					<button type="button" class="chip" onclick={() => (sheetOpen = true)} data-testid="kit-rp-open-sheet">Open panel</button>
				</div>
				<div class="h-16 w-3/4 rounded-card bg-surface"></div>
				<div class="ml-auto h-10 w-1/2 rounded-card bg-raised"></div>
				<div class="h-24 w-4/5 rounded-card bg-surface"></div>
			</div>
			<RightPanel
				{tabs}
				bind:active={sheetActive}
				bind:open={sheetOpen}
				mode="sheet"
				contained
				title="Gus"
				back={sheetRoutine ? { label: 'Routine', onback: () => (sheetEditing = null) } : undefined}
				onclose={() => (sheetEditing = null)}
			>
				{#snippet panel(tab)}
					{#if sheetRoutine}
						{@render editor(sheetRoutine)}
					{:else}
						{@render content(tab, (id) => (sheetEditing = id))}
					{/if}
				{/snippet}
			</RightPanel>
		</div>
	</div>
</div>
