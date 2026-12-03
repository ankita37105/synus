<script module lang="ts">
export interface BuiltinItem {
	type: 'google' | 'github';
	name: string;
	description: string;
	/** non-empty = cannot be added, and why */
	unavailable: string;
}
</script>

<script lang="ts">
	// "Plugins" dialog: Marketplace / Yours tabs, search, category rail, one row per service with Add / Added.
	import type { CatalogEntry, Connector } from '$lib/api';
	import { accountsOf, kindLabel, pluginCategories, pluginEntries, FEATURED } from '$lib/util/connectors';
	import Modal from '../Modal.svelte';
	import Icon from '../Icon.svelte';
	import ConnectorIcon from './ConnectorIcon.svelte';

	interface Props {
		open: boolean;
		catalog: CatalogEntry[];
		connectors: Connector[];
		builtins: BuiltinItem[];
		busy: string;
		onclose: () => void;
		onadd: (entry: CatalogEntry) => void;
		onaddbuiltin: (type: 'google' | 'github') => void;
		onremove: (c: Connector) => void;
		oncustom: () => void;
	}
	let { open, catalog, connectors, builtins, busy, onclose, onadd, onaddbuiltin, onremove, oncustom }: Props = $props();

	const uid = $props.id();
	let tab = $state<'market' | 'yours'>('market');
	let query = $state('');
	let category = $state(FEATURED);

	const categories = $derived(pluginCategories(catalog));
	const entries = $derived(pluginEntries(catalog, query, category));
	const showBuiltins = $derived(
		(!query.trim() && category === FEATURED) ||
			builtins.some((b) => query.trim() && `${b.name} ${b.description}`.toLowerCase().includes(query.trim().toLowerCase()))
	);
	const shownBuiltins = $derived(
		builtins.filter((b) => !query.trim() || `${b.name} ${b.description}`.toLowerCase().includes(query.trim().toLowerCase()))
	);
	const yours = $derived(connectors);
	const iconOf = (c: Connector) => catalog.find((e) => e.id === c.catalog_id)?.icon_url;
	const tabs = [
		{ id: 'market', label: 'Marketplace' },
		{ id: 'yours', label: 'Yours' }
	] as const;

	/** Left/Right/Home/End move between the tabs, selecting and focusing the new one */
	function tabKeys(e: KeyboardEvent) {
		const keys = ['ArrowRight', 'ArrowLeft', 'Home', 'End'];
		if (!keys.includes(e.key)) return;
		const i = tabs.findIndex((t) => t.id === tab);
		let n = i;
		if (e.key === 'Home') n = 0;
		else if (e.key === 'End') n = tabs.length - 1;
		else if (e.key === 'ArrowRight') n = (i + 1) % tabs.length;
		else n = (i - 1 + tabs.length) % tabs.length;
		e.preventDefault();
		const next = tabs[n];
		if (!next) return;
		tab = next.id;
		(e.currentTarget as HTMLElement).querySelector<HTMLElement>(`[data-tab="${next.id}"]`)?.focus();
	}
</script>

<Modal {open} title="Plugins" description="Add services your bots can use. You can add several accounts of the same service." width="max-w-3xl" {onclose}>
	<div class="flex flex-col gap-4" data-testid="plugins-dialog">
		<div class="flex flex-wrap items-center gap-3">
			<div role="tablist" tabindex="-1" aria-label="Plugins" class="inline-flex gap-0.5 rounded-full border border-border p-0.5" onkeydown={tabKeys}>
				{#each tabs as t (t.id)}
					<button
						type="button"
						role="tab"
						id="{uid}-tab-{t.id}"
						data-tab={t.id}
						tabindex={tab === t.id ? 0 : -1}
						aria-selected={tab === t.id}
						aria-controls="{uid}-panel"
						class="pressable inline-flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-4 text-label {tab === t.id ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}"
						onclick={() => (tab = t.id)}
					>
						{t.label}{#if t.id === 'yours' && yours.length}<span class="text-xs text-muted">{yours.length}</span>{/if}
					</button>
				{/each}
			</div>
			{#if tab === 'market'}
				<label class="relative min-w-48 flex-1">
					<span class="sr-only">Search plugins</span>
					<span class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-subtle"><Icon name="search" size={14} /></span>
					<input
						type="search"
						bind:value={query}
						placeholder="Search plugins"
						autocomplete="off"
						class="h-9 coarse:h-11 w-full rounded-full border border-border bg-surface pl-9 pr-3 text-sm text-fg placeholder:text-subtle focus:border-border-strong focus:outline-none"
					/>
				</label>
			{/if}
		</div>

		<div id="{uid}-panel" role="tabpanel" aria-labelledby="{uid}-tab-{tab}" class="min-h-80">
			{#if tab === 'market'}
				<div class="flex flex-col gap-4 sm:flex-row">
					<nav aria-label="Plugin categories" class="flex shrink-0 gap-1 overflow-x-auto sm:w-44 sm:flex-col sm:overflow-visible">
						{#each categories as c (c)}
							<button
								type="button"
								aria-current={!query.trim() && category === c ? 'true' : undefined}
								class="pressable rounded-card px-3 py-1.5 coarse:min-h-11 text-left text-sm whitespace-nowrap {!query.trim() && category === c ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}"
								onclick={() => {
									category = c;
									query = '';
								}}>{c}</button
							>
						{/each}
					</nav>
					<div class="max-h-[56vh] min-w-0 flex-1 overflow-y-auto">
						<p class="sr-only" role="status" aria-live="polite">{entries.length + (showBuiltins ? shownBuiltins.length : 0)} plugins shown</p>
						<ul class="divide-y divide-border" aria-label="Plugins">
							{#if showBuiltins}
								{#each shownBuiltins as b (b.type)}
									{@const n = connectors.filter((c) => c.type === b.type).length}
									<li class="flex items-center gap-3 py-3" data-testid="plugin-row" data-name={b.name}>
										<ConnectorIcon name={b.name} />
										<div class="min-w-0 flex-1">
											<p class="truncate text-label">{b.name}</p>
											<p class="line-clamp-2 text-sm text-muted">{b.unavailable || b.description}</p>
										</div>
										{#if n}<span class="inline-flex items-center gap-1 text-sm text-done"><Icon name="check" size={14} />Added{n > 1 ? ` (${n})` : ''}</span>{/if}
										<button
											type="button"
											class="pressable h-8 coarse:h-11 shrink-0 rounded-full border border-border px-4 text-label hover:border-border-strong disabled:opacity-50"
											aria-label="{n ? 'Add another account to' : 'Add'} {b.name}"
											disabled={!!b.unavailable || busy === b.type}
											onclick={() => onaddbuiltin(b.type)}>{n ? 'Add another' : 'Add'}</button
										>
									</li>
								{/each}
							{/if}
							{#each entries as e (e.id)}
								{@const accts = accountsOf(connectors, e)}
								<li class="flex items-center gap-3 py-3" data-testid="plugin-row" data-name={e.name}>
									<ConnectorIcon name={e.name} iconUrl={e.icon_url} />
									<div class="min-w-0 flex-1">
										<p class="truncate text-label">{e.name} <span class="ml-1 text-xs font-normal text-subtle">{kindLabel(e.kind)}</span></p>
										<p class="line-clamp-2 text-sm text-muted">{e.description}</p>
									</div>
									{#if accts.length}
										<span class="inline-flex items-center gap-1 text-sm text-done"><Icon name="check" size={14} />Added{accts.length > 1 ? ` (${accts.length})` : ''}</span>
									{/if}
									<button
										type="button"
										class="pressable h-8 coarse:h-11 shrink-0 rounded-full border border-border px-4 text-label hover:border-border-strong disabled:opacity-50"
										aria-label="{accts.length ? 'Add another account to' : e.kind === 'node_local' ? 'Set up' : 'Add'} {e.name}"
										disabled={busy === e.id}
										onclick={() => onadd(e)}>{accts.length ? 'Add another' : e.kind === 'node_local' ? 'Set up' : 'Add'}</button
									>
								</li>
							{/each}
						</ul>
						{#if entries.length === 0 && !(showBuiltins && shownBuiltins.length)}
							<p class="py-10 text-center text-sm text-muted">No plugins match. Try another word, or add your own MCP server.</p>
						{/if}
						<div class="pt-3">
							<button type="button" class="pressable inline-flex h-8 coarse:h-11 items-center gap-1.5 rounded-full px-3 text-sm text-muted hover:text-fg" onclick={oncustom}>
								<Icon name="plus" size={14} /> Add custom MCP server
							</button>
						</div>
					</div>
				</div>
			{:else if yours.length === 0}
				<p class="py-12 text-center text-sm text-muted">Nothing added yet. Open the Marketplace and press Add.</p>
			{:else}
				<ul class="max-h-[60vh] divide-y divide-border overflow-y-auto" aria-label="Your plugins">
					{#each yours as c (c.id)}
						<li class="flex items-center gap-3 py-3" data-testid="plugin-account" data-label={c.label}>
							<ConnectorIcon name={c.label} iconUrl={iconOf(c)} />
							<div class="min-w-0 flex-1">
								<p class="truncate text-label">{c.label}</p>
								<p class="truncate text-sm text-muted">{c.account || (c.status === 'connected' ? 'Connected' : 'Needs attention')}</p>
							</div>
							<span class="inline-flex items-center gap-1 text-sm {c.status === 'connected' ? 'text-done' : 'text-danger'}">
								{#if c.status === 'connected'}<Icon name="check" size={14} />Added{:else}Needs sign-in{/if}
							</span>
							<button
								type="button"
								class="pressable h-8 coarse:h-11 shrink-0 rounded-full border border-border px-4 text-label hover:border-border-strong"
								aria-label="Remove {c.label}"
								onclick={() => onremove(c)}>Remove</button
							>
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	</div>
</Modal>
