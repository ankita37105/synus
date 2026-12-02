<script lang="ts">
	// Right panel "Overview": the default view. Stacked sections (who this bot is and where it runs,
	// routines, helpers working now, files, board / work log), each with "See all" that drills into
	// the full tab. The tab buttons stay in the header, so every existing view is still one click away.
	import { onMount } from 'svelte';
	import { api, type Bot, type FileInfo, type SubAgent } from '$lib/api';
	import type { Routine } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { schedulesText } from '$lib/components/routines/schedule';
	import { botLook } from '$lib/state/bots.svelte';
	import PanelSection from './PanelSection.svelte';
	import type { ShellTab } from '$lib/state/panel.svelte';

	interface Props {
		bot: Bot;
		/** "Synus cloud" or the server's name; empty when unknown */
		runsOn?: string;
		/** helpers working now (running / waiting / queued) */
		helpers?: SubAgent[];
		helperTotal?: number;
		files?: FileInfo[];
		fileCount?: number;
		/** open a full tab; `open` is a routine id or 'new' for the routines editor */
		ondrill: (tab: ShellTab, open?: string) => void;
	}
	let { bot, runsOn = '', helpers = [], helperTotal = 0, files = [], fileCount = 0, ondrill }: Props = $props();

	let routines = $state<Routine[]>([]);
	let loaded = $state(false);
	onMount(() => {
		let gone = false;
		api
			.routines(bot.id)
			.then((l) => {
				if (!gone) routines = l;
			})
			.catch(() => {})
			.finally(() => {
				if (!gone) loaded = true;
			});
		return () => (gone = true);
	});
	const shownRoutines = $derived(
		[...routines].sort((a, b) => Number(b.enabled) - Number(a.enabled) || a.name.localeCompare(b.name)).slice(0, 4)
	);
	const recentFiles = $derived(files.slice(0, 3));
	const STATE: Record<string, string> = { running: 'Working', waiting: 'Needs you', queued: 'Queued', paused: 'Paused' };

	const seeAll = 'pressable rounded-full px-2.5 py-1 text-sm text-muted hover:bg-hover hover:text-fg coarse:min-h-11';
	const row = 'pressable flex w-full min-w-0 items-center gap-3 rounded-card px-3 py-2 text-left hover:bg-hover coarse:min-h-11';
</script>

<div class="flex flex-col divide-y divide-border pb-4" data-testid="overview-tab">
	<section class="flex flex-col items-center gap-2 px-4 pb-4 pt-5 text-center" data-testid="overview-identity">
		<BotAvatar look={botLook(bot)} size={56} />
		<h2 class="max-w-full truncate text-lg font-medium text-fg">{bot.name}</h2>
		<div class="flex flex-wrap items-center justify-center gap-1.5">
			{#if bot.label}<span class="rounded-full bg-raised px-2 py-0.5 text-micro text-fg-2" data-testid="overview-label">{bot.label}</span>{/if}
			{#if runsOn}<span class="inline-flex items-center gap-1 text-sm text-subtle" data-testid="overview-runs-on"><Icon name="globe" size={12} /> Runs on {runsOn}</span>{/if}
		</div>
	</section>

	<div data-testid="overview-routines">
		<PanelSection title="Routines" onadd={() => ondrill('routines', 'new')} addLabel="Add routine">
			{#if !loaded}
				<p class="px-3 py-2 text-sm text-subtle">Loading…</p>
			{:else if !shownRoutines.length}
				<p class="px-3 py-2 text-sm text-subtle">Nothing scheduled yet.</p>
			{:else}
				{#each shownRoutines as r (r.id)}
					<button type="button" class={row} data-testid="overview-routine" onclick={() => ondrill('routines', r.id)}>
						<span class="grid h-7 w-7 shrink-0 place-items-center rounded-full {r.enabled ? 'bg-done-soft text-done' : 'bg-raised text-subtle'}" aria-hidden="true"><Icon name="clock" size={16} /></span>
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="truncate text-label {r.enabled ? 'text-fg' : 'text-muted'}">{r.name || 'Untitled routine'}</span>
							<span class="truncate text-sm text-subtle">{r.enabled ? schedulesText(r.schedules) : 'Off'}</span>
						</span>
					</button>
				{/each}
			{/if}
			{#if routines.length > shownRoutines.length || (loaded && routines.length)}
				<div class="px-1"><button type="button" class={seeAll} data-testid="overview-see-routines" aria-label="See all routines" onclick={() => ondrill('routines')}>See all{routines.length > shownRoutines.length ? ` (${routines.length})` : ''}</button></div>
			{/if}
		</PanelSection>
	</div>

	<div data-testid="overview-helpers">
		<PanelSection title="Helpers" meta={helperTotal ? String(helperTotal) : undefined}>
			{#if !helpers.length}
				<p class="px-3 py-2 text-sm text-subtle">{helperTotal ? 'No helpers working right now.' : 'No helpers in this chat.'}</p>
			{:else}
				{#each helpers.slice(0, 4) as h (h.id)}
					<button type="button" class={row} data-testid="overview-helper" onclick={() => ondrill('helpers')}>
						<Icon name="users" size={16} />
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="truncate text-label text-fg">{h.name}</span>
							<span class="truncate text-sm text-subtle">{h.current_step || h.goal}</span>
						</span>
						<span class="shrink-0 text-micro text-muted">{STATE[h.status] ?? h.status}</span>
					</button>
				{/each}
			{/if}
			{#if helperTotal}<div class="px-1"><button type="button" class={seeAll} data-testid="overview-see-helpers" aria-label="See all helpers" onclick={() => ondrill('helpers')}>See all</button></div>{/if}
		</PanelSection>
	</div>

	<div data-testid="overview-files">
		<PanelSection title="Files" meta={fileCount ? String(fileCount) : undefined}>
			{#if !recentFiles.length}
				<p class="px-3 py-2 text-sm text-subtle">No files in this chat yet.</p>
			{:else}
				{#each recentFiles as f (f.id)}
					<button type="button" class={row} data-testid="overview-file" onclick={() => ondrill('files')}>
						<Icon name="file" size={16} /><span class="min-w-0 flex-1 truncate text-label text-fg">{f.name}</span>
					</button>
				{/each}
			{/if}
			{#if fileCount}<div class="px-1"><button type="button" class={seeAll} data-testid="overview-see-files" aria-label="See all files" onclick={() => ondrill('files')}>See all</button></div>{/if}
		</PanelSection>
	</div>

	<div data-testid="overview-work">
		<PanelSection title="Work">
			<button type="button" class={row} data-testid="overview-board" aria-label="See all board" onclick={() => ondrill('board')}>
				<Icon name="folder" size={16} /><span class="min-w-0 flex-1 truncate text-label text-fg">Board</span><span class="text-sm text-muted">See all</span>
			</button>
			<button type="button" class={row} data-testid="overview-log" aria-label="See all work log" onclick={() => ondrill('log')}>
				<Icon name="clock" size={16} /><span class="min-w-0 flex-1 truncate text-label text-fg">Work log</span><span class="text-sm text-muted">See all</span>
			</button>
		</PanelSection>
	</div>
</div>
