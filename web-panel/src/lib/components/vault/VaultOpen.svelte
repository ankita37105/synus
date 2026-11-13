<script lang="ts">
	// The open vault: tabs for passwords, API keys, notes and saved sessions, plus servers.
	import { app } from '$lib/state/app.svelte';
	import type { VaultItem } from '$lib/vault/items';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';
	import SecretList from '../SecretList.svelte';
	import Segmented from '../Segmented.svelte';
	import ItemList from './ItemList.svelte';
	import ItemModal from './ItemModal.svelte';
	import ServersPanel from './ServersPanel.svelte';
	import SessionsPanel from './SessionsPanel.svelte';

	type Tab = 'passwords' | 'api' | 'notes' | 'sessions' | 'servers';
	let tab = $state<Tab>('passwords');
	let modal = $state<{ type: 'login' | 'env' | 'note'; existing: VaultItem | null } | null>(null);
	let legacyOpen = $state(false);

	const legacy = $derived(app.secrets.filter((s) => s.kind === 'env'));
	const counts = $derived({
		passwords: vault.items.filter((i) => i.type === 'login').length,
		api: vault.items.filter((i) => i.type === 'env').length,
		notes: vault.items.filter((i) => i.type === 'note').length,
		sessions: vault.items.filter((i) => i.type === 'session').length
	});
</script>

<div class="mb-6 flex flex-wrap items-center gap-3">
	<span class="inline-flex items-center gap-2 text-sm text-muted"><Icon name="lock" size={14} /> Vault is open</span>
	<span class="flex-1"></span>
	<Button size="sm" onclick={() => vault.lock(true)}><Icon name="lock" size={14} /> Lock vault</Button>
</div>

<div class="mb-8">
	<Segmented
		label="Vault"
		bind:value={tab}
		options={[
			{ value: 'passwords', label: 'Passwords', count: counts.passwords },
			{ value: 'api', label: 'API keys', count: counts.api },
			{ value: 'notes', label: 'Notes', count: counts.notes },
			{ value: 'sessions', label: 'Sessions', count: counts.sessions },
			{ value: 'servers', label: 'Servers' }
		]}
	/>
</div>

{#if vault.broken.length}
	<p class="mb-6 rounded-md border border-border-strong px-4 py-3 text-sm text-muted" role="status">
		{vault.broken.length} item{vault.broken.length === 1 ? '' : 's'} could not be opened and {vault.broken.length === 1 ? 'was' : 'were'} skipped (damaged, or from a newer version of Synus).
	</p>
{/if}

{#if tab === 'passwords'}
	<section>
		<div class="mb-1 flex items-center justify-between gap-3">
			<h3 class="text-label">Website logins</h3>
			<Button size="sm" variant="primary" onclick={() => (modal = { type: 'login', existing: null })}><Icon name="plus" size={14} /> Add login</Button>
		</div>
		<p class="mb-5 max-w-xl text-sm text-muted">Logins your agent may use on the websites you allow. It refers to them by name and never sees or prints them. Don’t paste passwords into chat.</p>
		<ItemList type="login" empty="No logins yet." onedit={(i) => (modal = { type: 'login', existing: i })} />
	</section>
{:else if tab === 'api'}
	<section>
		<div class="mb-1 flex items-center justify-between gap-3">
			<h3 class="text-label">API keys and environment variables</h3>
			<Button size="sm" variant="primary" onclick={() => (modal = { type: 'env', existing: null })}><Icon name="plus" size={14} /> Add key</Button>
		</div>
		<p class="mb-5 max-w-xl text-sm text-muted">Keys your agent can use in commands or web requests, only for the hosts you allow.</p>
		<ItemList type="env" empty="No keys yet." onedit={(i) => (modal = { type: 'env', existing: i })} />
	</section>
	{#if legacy.length}
		<section class="mt-10" data-testid="vault-legacy">
			<button type="button" class="pressable flex items-center gap-2 text-label" aria-expanded={legacyOpen} onclick={() => (legacyOpen = !legacyOpen)}>
				<Icon name="chevron-right" size={14} class={legacyOpen ? 'rotate-90' : ''} />
				Legacy (server-only) · {legacy.length}
			</button>
			{#if legacyOpen}
				<p class="mb-4 mt-2 max-w-xl text-sm text-muted">
					These were saved before the vault, and each lives only on its server. They can’t be read back here, so to move one into the vault add it above with the same value, then delete it from this list.
				</p>
				<SecretList kind="env" empty="No legacy items." />
			{/if}
		</section>
	{/if}
{:else if tab === 'notes'}
	<section>
		<div class="mb-1 flex items-center justify-between gap-3">
			<h3 class="text-label">Secure notes</h3>
			<Button size="sm" variant="primary" onclick={() => (modal = { type: 'note', existing: null })}><Icon name="plus" size={14} /> Add note</Button>
		</div>
		<p class="mb-5 max-w-xl text-sm text-muted">Private text only you can read. Servers never receive notes.</p>
		<ItemList type="note" empty="No notes yet." onedit={(i) => (modal = { type: 'note', existing: i })} />
	</section>
{:else if tab === 'sessions'}
	<section>
		<h3 class="text-label">Saved sessions</h3>
		<p class="mb-5 mt-1 max-w-xl text-sm text-muted">After your agent logs in to a site, your servers can save the session here so the next visit starts signed in. Forget a session and servers delete it too.</p>
		<SessionsPanel />
		<h4 class="mb-2 mt-10 text-label">Saved copies in your vault</h4>
		<ItemList type="session" empty="No saved sessions yet." />
	</section>
{:else}
	<ServersPanel />
{/if}

<ItemModal type={modal?.type ?? null} existing={modal?.existing ?? null} onclose={() => (modal = null)} />
