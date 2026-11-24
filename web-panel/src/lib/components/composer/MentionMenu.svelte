<script lang="ts">
	// The @mention popup: bots matching `query`, best first. Focus stays in the textarea (the
	// combobox): the textarea forwards keys through handleKey() and points aria-activedescendant at
	// `activeId`. Arrows move, Enter/Tab pick, Escape closes. Ranking lives in ./mentions.ts.
	import type { BotSummary } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import { rankBots } from './mentions';

	interface Props {
		query: string;
		bots: BotSummary[];
		/** listbox id: the textarea's aria-controls */
		id: string;
		/** the highlighted option's element id, for the textarea's aria-activedescendant */
		activeId?: string;
		limit?: number;
		onselect: (bot: BotSummary) => void;
		onclose?: () => void;
		class?: string;
	}
	let { query, bots, id, activeId = $bindable(), limit = 8, onselect, onclose, class: cls = '' }: Props = $props();

	const matches = $derived(rankBots(bots, query, limit));
	let active = $state(0);
	// a new query starts at the top
	$effect(() => {
		void query;
		active = 0;
	});
	$effect(() => {
		if (active >= matches.length) active = Math.max(0, matches.length - 1);
	});
	const optId = (i: number) => `${id}-opt-${i}`;
	$effect(() => {
		activeId = matches.length ? optId(active) : undefined;
	});
	let list = $state<HTMLUListElement | null>(null);
	$effect(() => {
		void active;
		list?.querySelector<HTMLElement>('[aria-selected="true"]')?.scrollIntoView?.({ block: 'nearest' });
	});

	/** Forward the textarea's keydown here; returns true when the menu used the key. */
	export function handleKey(e: KeyboardEvent): boolean {
		if (e.isComposing) return false;
		if (e.key === 'Escape') {
			e.preventDefault();
			e.stopPropagation();
			onclose?.();
			return true;
		}
		if (!matches.length) return false;
		if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
			e.preventDefault();
			const n = matches.length;
			active = (active + (e.key === 'ArrowDown' ? 1 : -1) + n) % n;
			return true;
		}
		if ((e.key === 'Enter' && !e.shiftKey) || (e.key === 'Tab' && !e.shiftKey)) {
			e.preventDefault();
			onselect(matches[active]!);
			return true;
		}
		if (e.key === 'Home' && e.ctrlKey) {
			e.preventDefault();
			active = 0;
			return true;
		}
		return false;
	}
	export function count(): number {
		return matches.length;
	}
</script>

<div class="overflow-hidden rounded-card border border-border bg-raised shadow-pop {cls}" data-testid="mention-menu">
	<div class="px-3 pb-1 pt-2 font-mono text-micro text-subtle" aria-hidden="true">
		{query ? `Bots matching “${query}”` : 'Mention a bot'}
	</div>
	{#if matches.length}
		<ul bind:this={list} {id} role="listbox" aria-label="Bots" class="max-h-64 overflow-y-auto px-1 pb-1">
			{#each matches as bot, i (bot.id)}
				<!-- keys are handled by the combobox (the textarea) via handleKey; options never take focus -->
				<!-- svelte-ignore a11y_click_events_have_key_events -->
				<li
					id={optId(i)}
					role="option"
					aria-selected={i === active}
					class="flex cursor-pointer items-center gap-2.5 rounded-ctl px-2 py-1.5 text-sm {i === active ? 'bg-active text-fg' : 'text-fg-2'}"
					data-testid="mention-option"
					onmousedown={(e) => e.preventDefault()}
					onmousemove={() => (active = i)}
					onclick={() => onselect(bot)}
				>
					<BotAvatar look={bot.look} size="sm" status={bot.status} />
					<span class="min-w-0 flex-1 truncate font-medium">{bot.name}</span>
					{#if bot.label}<span class="shrink-0 truncate text-micro text-subtle">{bot.label}</span>{/if}
				</li>
			{/each}
		</ul>
	{:else}
		<ul {id} role="listbox" aria-label="Bots" class="px-1 pb-1">
			<li role="option" aria-selected="false" aria-disabled="true" class="px-2 py-2 text-sm text-muted" data-testid="mention-empty">No bots match “{query}”</li>
		</ul>
	{/if}
	<span class="sr-only" role="status" aria-live="polite">{matches.length === 1 ? '1 bot' : `${matches.length} bots`}</span>
</div>
