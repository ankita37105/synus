<script lang="ts">
	// Per-bot connector access: one row per connected connector with an Off / Read / Write switch.
	// A change shows at once and is sent to the hub (PUT /api/bots/{id}/connectors/{cid}); if the hub
	// refuses, the row goes back to what it was and a toast says why. With no connectors there is a
	// link to Settings → Connectors. `load` / `save` can be replaced (design kit, tests).
	import { untrack } from 'svelte';
	import { api, ACCESS_LABEL, errMessage, type BotConnector, type ConnectorAccess } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	interface Props {
		botId: string;
		load?: (botId: string) => Promise<BotConnector[]>;
		save?: (botId: string, connectorId: string, access: ConnectorAccess) => Promise<unknown>;
		class?: string;
	}
	let { botId, load = (id) => api.botConnectors(id), save = (id, cid, a) => api.setBotConnectorAccess(id, cid, a), class: cls = '' }: Props = $props();

	const uid = $props.id();
	const LEVELS: ConnectorAccess[] = ['off', 'read', 'write'];
	const NOTE: Record<ConnectorAccess, string> = {
		off: 'This bot cannot use it.',
		read: 'It can look things up, not change anything.',
		write: 'It can also send, create and change things.'
	};

	let items = $state<BotConnector[] | null>(null);
	let loadError = $state('');
	let seq = 0;

	$effect(() => {
		const id = botId;
		const fn = load;
		untrack(() => void run(id, fn));
	});
	async function run(id: string, fn: typeof load) {
		const mine = ++seq;
		items = null;
		loadError = '';
		try {
			const list = await fn(id);
			if (mine === seq) items = list;
		} catch (e) {
			if (mine === seq) {
				items = [];
				loadError = errMessage(e);
			}
		}
	}

	async function set(c: BotConnector, access: ConnectorAccess) {
		if (c.access === access) return;
		const prev = c.access;
		const id = botId;
		patch(c.connector_id, access);
		try {
			await save(id, c.connector_id, access);
		} catch (e) {
			if (id === botId) patch(c.connector_id, prev);
			toast.err(e);
		}
	}
	function patch(cid: string, access: ConnectorAccess) {
		items = (items ?? []).map((x) => (x.connector_id === cid ? { ...x, access } : x));
	}
</script>

<section class="flex flex-col gap-3 {cls}" aria-labelledby="{uid}-h" data-testid="bot-connectors">
	<div class="flex flex-col gap-0.5">
		<h3 id="{uid}-h" class="text-label">Connectors</h3>
		<p class="text-sm text-subtle">What this bot may use from your connected accounts.</p>
	</div>

	{#if items === null}
		<div class="flex justify-center py-4"><Spinner /></div>
	{:else if loadError}
		<p class="rounded-card bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="bot-connectors-error">{loadError}</p>
	{:else if items.length === 0}
		<p class="rounded-card border border-border px-3 py-3 text-sm text-muted" data-testid="bot-connectors-empty">
			No connectors yet.
			<a class="text-accent underline-offset-2 hover:underline" href="/settings/connectors">Connect one in Settings → Connectors</a>
			and choose here what this bot may do with it.
		</p>
	{:else}
		<ul class="flex flex-col gap-2">
			{#each items as c (c.connector_id)}
				<li class="flex flex-col gap-1.5 rounded-card border border-border px-3 py-2.5" data-testid="bot-connector-row" data-connector={c.connector_id} data-access={c.access}>
					<div class="flex items-center justify-between gap-3">
						<span class="min-w-0 truncate text-base font-medium" id="{uid}-{c.connector_id}">{c.name}</span>
						<div role="group" aria-labelledby="{uid}-{c.connector_id}" class="inline-flex shrink-0 gap-0.5 rounded-full border border-border p-0.5">
							{#each LEVELS as l (l)}
								<button
									type="button"
									aria-pressed={c.access === l}
									class="pressable h-7 coarse:h-11 coarse:min-w-11 rounded-full px-3 text-sm {c.access === l ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}"
									data-testid="bot-connector-{l}"
									onclick={() => set(c, l)}
								>
									{ACCESS_LABEL[l]}
								</button>
							{/each}
						</div>
					</div>
					<p class="text-sm text-muted">{NOTE[c.access]}</p>
				</li>
			{/each}
		</ul>
	{/if}
</section>
