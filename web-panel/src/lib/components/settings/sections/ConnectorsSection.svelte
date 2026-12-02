<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import {
		connectorsApi,
		errMessage,
		type CatalogEntry,
		type Connector,
		type ConnectorAvailability
	} from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { settingsUrl } from '$lib/state/settings-url';
	import {
		categoriesOf,
		filterCatalog,
		kindLabel,
		needsDialog,
		oauthErrorMessage,
		safeAuthUrl,
		typeName
	} from '$lib/util/connectors';
	import Button from '$lib/components/Button.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Input from '$lib/components/Input.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConnectorCard from '$lib/components/connectors/ConnectorCard.svelte';
	import ConnectorRow from '$lib/components/connectors/ConnectorRow.svelte';
	import ConnectModal from '$lib/components/connectors/ConnectModal.svelte';
	import CustomMcpModal from '$lib/components/connectors/CustomMcpModal.svelte';
	import GoogleScopesModal from '$lib/components/connectors/GoogleScopesModal.svelte';
	import PluginsDialog from '$lib/components/connectors/PluginsDialog.svelte';
	import NodeLocalModal from '$lib/components/connectors/NodeLocalModal.svelte';
	import ConnectorActivity from '$lib/components/connectors/ConnectorActivity.svelte';
	import PrivateModeModal from '$lib/components/connectors/PrivateModeModal.svelte';
	import SettingsSection from '../SettingsSection.svelte';
	import { vault } from '$lib/vault/vault.svelte';
	import { findConnectorDek } from '$lib/vault/connector';

	let loading = $state(true);
	let loadError = $state('');
	let connectors = $state<Connector[]>([]);
	let available = $state<ConnectorAvailability[]>([]);
	let catalog = $state<CatalogEntry[]>([]);
	let catalogError = $state('');

	let query = $state('');
	let category = $state('');
	let busy = $state('');

	let connectEntry = $state<CatalogEntry | null>(null);
	let nodeEntry = $state<CatalogEntry | null>(null);
	let customOpen = $state(false);
	let googleOpen = $state(false);
	let pluginsOpen = $state(false);
	let toRemove = $state<Connector | null>(null);
	let tab = $state<'accounts' | 'activity'>('accounts');
	let privateFor = $state<Connector | null>(null);
	let privateMode = $state<'enable' | 'unlock'>('enable');

	const categories = $derived(categoriesOf(catalog));
	const shown = $derived(filterCatalog(catalog, query, category));
	const availOf = (type: string) => available.find((a) => a.type === type);
	const connectedIds = $derived(new Set(connectors.map((c) => c.catalog_id).filter(Boolean)));
	const iconOf = (c: Connector) => catalog.find((e) => e.id === c.catalog_id)?.icon_url;
	const hasType = (type: string) => connectors.some((c) => c.type === type);

	async function load() {
		try {
			const r = await connectorsApi.list();
			connectors = r.connectors;
			available = r.available;
			loadError = '';
		} catch (e) {
			loadError = errMessage(e);
		}
		try {
			catalog = await connectorsApi.catalog();
			catalogError = '';
		} catch (e) {
			catalogError = errMessage(e);
		}
		loading = false;
	}

	onMount(async () => {
		// back from the provider's sign-in: ?connected=<type> or ?error=<code> on the page that has ?settings=connectors
		const connected = page.url.searchParams.get('connected');
		const error = page.url.searchParams.get('error');
		await load();
		if (connected) {
			const name = catalog.find((c) => c.id === connected)?.name ?? typeName(connected);
			toast.ok(`${name} connected.`);
		} else if (error) {
			toast.err(oauthErrorMessage(error));
		}
		if (connected || error) await goto(settingsUrl({ pathname: page.url.pathname, search: '' }, 'connectors'), { replaceState: true, noScroll: true, keepFocus: true });
	});

	/** OAuth is a full-page redirect to the provider; the hub sends the user back here. */
	function redirectTo(url: string) {
		const safe = safeAuthUrl(url);
		if (!safe) return void toast.err('Synus received an unexpected sign-in address, so nothing was opened.');
		window.location.assign(safe);
	}

	async function startBuiltin(type: 'google' | 'github', scopes?: string[]) {
		busy = type;
		try {
			const r = await connectorsApi.start(type, scopes?.length ? { scopes } : {});
			googleOpen = false;
			redirectTo(r.auth_url);
		} catch (e) {
			toast.err(e);
		} finally {
			busy = '';
		}
	}

	async function connectEntryDirect(entry: CatalogEntry) {
		if (entry.kind === 'node_local') {
			nodeEntry = entry;
		} else if (needsDialog(entry)) {
			connectEntry = entry;
		} else {
			busy = entry.id;
			try {
				const r = await connectorsApi.connectCatalog(entry.id);
				finished(entry, r.auth_url);
			} catch (e) {
				toast.err(e);
			} finally {
				busy = '';
			}
		}
	}

	async function finished(entry: CatalogEntry, authUrl?: string) {
		connectEntry = null;
		if (authUrl) return redirectTo(authUrl);
		toast.ok(`${entry.name} connected.`);
		await load();
	}

	async function customDone(c: Connector | null, authUrl?: string) {
		customOpen = false;
		if (authUrl) return redirectTo(authUrl);
		if (!c) return;
		toast.ok(`${c.label} connected.`);
		await load();
	}

	async function remove() {
		const c = toRemove;
		if (!c) return;
		try {
			await connectorsApi.remove(c.id);
			connectors = connectors.filter((x) => x.id !== c.id);
			toRemove = null;
			toast.ok(`${c.label} disconnected.`);
		} catch (e) {
			toast.err(e);
		}
	}

	async function privateAction(c: Connector, action: 'enable' | 'unlock' | 'lock' | 'disable') {
		if (action === 'enable' || action === 'unlock') {
			privateMode = action;
			privateFor = c;
			return;
		}
		try {
			if (action === 'lock') await connectorsApi.lock(c.id);
			else {
				await connectorsApi.privateDisable(c.id);
				// the DEK in the Private Vault is no longer needed (best effort; a locked vault keeps it, harmless)
				const dek = vault.isOpen ? findConnectorDek(vault.items, c.id) : null;
				if (dek) await vault.remove(dek).catch(() => {});
			}
			toast.ok(action === 'lock' ? `${c.label} locked.` : `${c.label} is back to normal mode.`);
			await load();
		} catch (e) {
			toast.err(e);
		}
	}

	function reconnect(c: Connector) {
		if (c.type === 'google' || c.type === 'github') void startBuiltin(c.type);
	}

	const google = $derived(availOf('google'));
	const github = $derived(availOf('github'));
</script>

<div class="mb-8 flex flex-wrap items-center gap-3">
	<Button variant="primary" size="sm" onclick={() => (pluginsOpen = true)}><Icon name="plug" size={14} /> Plugins</Button>
	<Segmented
		label="Connectors view"
		size="sm"
		bind:value={tab}
		options={[
			{ value: 'accounts', label: 'Accounts' },
			{ value: 'activity', label: 'Activity' }
		]}
	/>
</div>

{#if tab === 'activity'}
	<ConnectorActivity {connectors} />
{:else}
<SettingsSection
	id="conn-yours"
	title="Your connectors"
	description="Connect once and every bot can use it. Sign-in tokens stay on Synus and never reach your servers."
>
	{#if loading}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if loadError}
		<p class="text-sm text-danger" role="alert">{loadError}</p>
	{:else if connectors.length === 0}
		<p class="border-y border-border py-4 text-sm text-muted" data-testid="no-connectors">Nothing connected yet. Pick one below.</p>
	{:else}
		<ul class="space-y-2" aria-label="Connected accounts" data-testid="connected-list">
			{#each connectors as c (c.id)}
				<ConnectorRow
					connector={c}
					iconUrl={iconOf(c)}
					ondisconnect={() => (toRemove = c)}
					onreconnect={c.type === 'google' || c.type === 'github' ? () => reconnect(c) : undefined}
					onprivate={(a) => privateAction(c, a)}
				/>
			{/each}
		</ul>
	{/if}
</SettingsSection>

<SettingsSection id="conn-builtin" title="Built in" description="Sign in once. Sending, creating and uploading ask you first.">
	<ul class="grid gap-3 sm:grid-cols-2" aria-label="Built-in connectors">
		<ConnectorCard
			testid="builtin-card"
			name="Google"
			description="Gmail, Calendar and Drive. You choose what your bots can do."
			badge="Sign in"
			connected={hasType('google')}
			busy={busy === 'google'}
			unavailable={google?.enabled ? '' : 'Not configured on this Synus yet'}
			onaction={() => ((google?.scopes_available?.length ?? 0) > 0 ? (googleOpen = true) : startBuiltin('google'))}
		/>
		<ConnectorCard
			testid="builtin-card"
			name="GitHub"
			description="Search code and read repositories, open issues and comment."
			badge="Sign in"
			connected={hasType('github')}
			busy={busy === 'github'}
			unavailable={github?.enabled ? '' : 'Not configured on this Synus yet'}
			onaction={() => startBuiltin('github')}
		/>
	</ul>
</SettingsSection>

<SettingsSection
	id="conn-browse"
	title="Browse connectors"
	description={catalog.length ? `${catalog.length} apps and servers` : 'Hosted MCP servers and ones that run on your server.'}
>
	{#snippet actions()}
		<Button variant="secondary" size="sm" onclick={() => (customOpen = true)}><Icon name="plus" size={14} /> Add custom MCP server</Button>
	{/snippet}

	{#if catalogError}
		<p class="text-sm text-danger" role="alert">{catalogError}</p>
	{:else if loading}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else}
		<div class="mb-4 space-y-3">
			<Input label="Search connectors" type="search" bind:value={query} placeholder="Search by name or what it does" autocomplete="off" />
			<Segmented
				label="Category"
				size="sm"
				bind:value={category}
				options={[{ value: '', label: 'All' }, ...categories.map((c) => ({ value: c, label: c }))]}
			/>
		</div>
		<p class="sr-only" role="status" aria-live="polite">{shown.length} {shown.length === 1 ? 'connector' : 'connectors'} shown</p>
		{#if shown.length === 0}
			<EmptyState icon="search" title="No connectors match" body="Try another word, or add any MCP server with the custom option." />
		{:else}
			<ul class="grid gap-3 sm:grid-cols-2" aria-label="Available connectors" data-testid="catalog-grid">
				{#each shown as e (e.id)}
					<ConnectorCard
						name={e.name}
						description={e.description}
						badge={kindLabel(e.kind)}
						iconUrl={e.icon_url}
						connected={connectedIds.has(e.id)}
						busy={busy === e.id}
						actionLabel={e.kind === 'node_local' ? 'Set up' : 'Connect'}
						onaction={() => connectEntryDirect(e)}
					/>
				{/each}
			</ul>
		{/if}
	{/if}
</SettingsSection>
{/if}

<PluginsDialog
	open={pluginsOpen}
	{catalog}
	{connectors}
	busy={busy}
	builtins={[
		{ type: 'google', name: 'Google', description: 'Gmail, Calendar and Drive. You choose what your bots can do.', unavailable: google?.enabled ? '' : 'Not configured on this Synus yet' },
		{ type: 'github', name: 'GitHub', description: 'Search code and read repositories, open issues and comment.', unavailable: github?.enabled ? '' : 'Not configured on this Synus yet' }
	]}
	onclose={() => (pluginsOpen = false)}
	onadd={connectEntryDirect}
	onaddbuiltin={(t) => (t === 'google' && (google?.scopes_available?.length ?? 0) > 0 ? (googleOpen = true) : startBuiltin(t))}
	onremove={(c) => (toRemove = c)}
	oncustom={() => (customOpen = true)}
/>
<ConnectModal entry={connectEntry} onclose={() => (connectEntry = null)} ondone={finished} />
<NodeLocalModal entry={nodeEntry} onclose={() => (nodeEntry = null)} ondone={(e) => finished(e)} />
<CustomMcpModal open={customOpen} onclose={() => (customOpen = false)} ondone={customDone} />
<GoogleScopesModal
	open={googleOpen}
	scopes={google?.scopes_available ?? []}
	busy={busy === 'google'}
	onclose={() => (googleOpen = false)}
	onstart={(s) => startBuiltin('google', s)}
/>
<PrivateModeModal
	connector={privateFor}
	mode={privateMode}
	onclose={() => (privateFor = null)}
	ondone={async () => {
		privateFor = null;
		await load();
	}}
/>
<ConfirmModal
	open={!!toRemove}
	title="Disconnect {toRemove?.label ?? ''}?"
	body="Synus deletes the stored access and, where the provider allows it, revokes it. Your bots can no longer use it."
	confirmLabel="Disconnect"
	danger
	onconfirm={remove}
	onclose={() => (toRemove = null)}
/>
