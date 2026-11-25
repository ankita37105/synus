<script lang="ts">
	import { api, errMessage, type Project } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Select from '$lib/components/Select.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import CapacityBar, { capacityOf } from '$lib/components/CapacityBar.svelte';

	let name = $state('');
	let serverId = $state('auto');
	let creating = $state(false);
	let error = $state('');

	const serverOptions = $derived([
		{ value: 'auto', label: 'Auto (best available)' },
		...app.nodes.map((n) => ({ value: n.id, label: n.status === 'online' ? n.name : `${n.name} (${n.status === 'offline' ? 'offline' : n.status.replace('_', ' ')})` }))
	]);

	const serverOf = (p: Project) => (p.node_id ? app.nodes.find((n) => n.id === p.node_id) : undefined);
	// A project is busy while any of its chats has a task in flight; the hub refuses to move it then.
	function busy(p: Project): boolean {
		const ids = new Set(app.threads.filter((t) => t.project_id === p.id).map((t) => t.id));
		return Object.values(live.tasks).some(
			(t) => ids.has(t.thread_id) && (t.status === 'running' || t.status === 'waiting' || t.status === 'queued')
		);
	}

	// Queued tasks of this project: the server is full and the link holds them until a slot frees.
	function queuedCount(p: Project): number {
		const ids = new Set(app.threads.filter((t) => t.project_id === p.id).map((t) => t.id));
		return Object.values(live.tasks).filter((t) => ids.has(t.thread_id) && t.status === 'queued').length;
	}

	// ---- settings (max_parallel) ----
	const DEFAULT_PARALLEL = 4;
	const parallelOf = (p: Project) => p.max_parallel ?? DEFAULT_PARALLEL;
	let editing = $state<Project | null>(null);
	let parallel = $state('');
	let settingsBusy = $state(false);
	let settingsError = $state('');
	function openSettings(p: Project) {
		editing = p;
		parallel = String(parallelOf(p));
		settingsError = '';
	}
	async function saveSettings() {
		const p = editing;
		if (!p) return;
		const n = Number(parallel.trim());
		if (!Number.isInteger(n) || n < 1 || n > 32) return void (settingsError = 'Pick a whole number from 1 to 32.');
		settingsBusy = true;
		settingsError = '';
		try {
			await api.updateProject(p.id, { max_parallel: n });
			await app.refreshProjects();
			toast.ok(`${p.name} can now run ${n} chat${n === 1 ? '' : 's'} at once.`);
			editing = null;
		} catch (err) {
			settingsError = errMessage(err);
		} finally {
			settingsBusy = false;
		}
	}

	async function create(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		const n = name.trim();
		if (!n) return void (error = 'Give the project a name.');
		creating = true;
		try {
			await api.createProject({ name: n, ...(serverId !== 'auto' ? { node_id: serverId } : {}) });
			await app.refreshProjects();
			toast.ok(`Project “${n}” created.`);
			name = '';
			serverId = 'auto';
		} catch (err) {
			error = errMessage(err);
		} finally {
			creating = false;
		}
	}

	// ---- move ----
	let moving = $state<Project | null>(null);
	let moveTo = $state('');
	let moveBusy = $state(false);
	let moveError = $state('');
	const moveOptions = $derived(
		app.nodes
			.filter((n) => n.status === 'online' && n.id !== moving?.node_id)
			.map((n) => ({ value: n.id, label: n.name }))
	);
	function openMove(p: Project) {
		moving = p;
		moveError = '';
		moveTo = app.nodes.find((n) => n.status === 'online' && n.id !== p.node_id)?.id ?? '';
	}
	async function move() {
		const p = moving;
		if (!p || !moveTo) return;
		moveBusy = true;
		moveError = '';
		try {
			await api.updateProject(p.id, { node_id: moveTo });
			await app.refreshProjects();
			toast.ok(`${p.name} now runs on ${app.nodes.find((n) => n.id === moveTo)?.name ?? 'the new server'}.`);
			moving = null;
		} catch (err) {
			moveError = errMessage(err);
			void app.refreshProjects().catch(() => {});
		} finally {
			moveBusy = false;
		}
	}

	async function setStatus(p: Project, status: 'active' | 'archived') {
		try {
			await api.updateProject(p.id, { status });
			await app.refreshProjects();
			toast.ok(status === 'archived' ? `${p.name} archived.` : `${p.name} restored.`);
		} catch (err) {
			toast.err(err);
		}
	}

	let deleting = $state<Project | null>(null);
	async function remove() {
		const p = deleting;
		if (!p) return;
		try {
			await api.deleteProject(p.id);
			await Promise.all([app.refreshProjects(), app.refreshThreads()]);
			toast.ok(`${p.name} deleted. Its chats are kept as quick chats.`);
			deleting = null;
		} catch (err) {
			toast.err(err);
		}
	}

	const active = $derived(app.projects.filter((p) => p.status === 'active'));
	const archived = $derived(app.projects.filter((p) => p.status === 'archived'));
</script>

<svelte:head><title>Projects · Synus</title></svelte:head>

{#snippet card(p: Project)}
	{@const srv = serverOf(p)}
	{@const isBusy = busy(p)}
	{@const waiting = queuedCount(p)}
	{@const cap = capacityOf(srv)}
	<li class="rise rounded-xl border border-border p-5" data-testid="project-card" data-project={p.name}>
		<div class="flex items-start gap-3">
			<span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-full border border-border text-muted"><Icon name="folder" size={18} /></span>
			<div class="min-w-0 flex-1">
				<h3 class="truncate text-base font-medium leading-tight">{p.name}</h3>
				<p class="truncate font-mono text-xs text-subtle" style="letter-spacing:0">~/synus/projects/{p.slug}/</p>
			</div>
			<span class="flex shrink-0 items-center gap-2">
				{#if isBusy}<Badge tone="warn">Working</Badge>{/if}
				<Badge tone={p.status === 'active' ? 'ok' : 'neutral'}>{p.status === 'active' ? 'Active' : 'Archived'}</Badge>
			</span>
		</div>

		<p class="mt-4 flex items-center gap-2 text-sm" data-testid="project-server">
			<Icon name="server" size={14} class="text-subtle" />
			{#if srv}
				<Dot state={srv.status === 'online' ? 'done' : 'idle'} size={7} label={srv.status === 'online' ? 'Online:' : 'Offline:'} />
				<span>{srv.name}</span>
				<span class="text-subtle">· {srv.status === 'online' ? 'online' : srv.status === 'offline' ? 'offline' : srv.status.replace('_', ' ')}</span>
			{:else if p.node_id}
				<span class="text-muted">A server that is no longer connected</span>
			{:else}
				<span class="text-muted">Auto</span>
				<span class="text-subtle">· picked when the first task starts</span>
			{/if}
		</p>
		{#if srv && cap}
			<p class="mt-2 pl-[22px]"><CapacityBar capacity={cap} compact /></p>
		{/if}
		{#if waiting > 0}
			<p class="mt-2 flex items-center gap-2 text-sm text-waiting" data-testid="project-queued">
				<Dot state="waiting" size={7} />
				{waiting > 1 ? `${waiting} tasks waiting` : 'Waiting'} for a free slot on {srv?.name ?? 'its server'}
			</p>
		{/if}
		<p class="meta mt-2" data-testid="project-parallel">{parallelOf(p)} chat{parallelOf(p) === 1 ? '' : 's'} can run at once</p>

		<div class="mt-4 flex flex-wrap items-center gap-1 border-t border-border pt-3">
			{#if p.status === 'active'}
				<Button variant="secondary" size="sm" href="/chat?project={p.id}" label="New chat in {p.name}">New chat</Button>
				<Button variant="ghost" size="sm" href="/projects/{p.id}/board" label="Board for {p.name}">Board</Button>
				<span title={isBusy ? 'A task is running. You can move this project when it finishes.' : ''}>
					<Button variant="ghost" size="sm" label="Move {p.name} to another server" disabled={isBusy || app.nodes.length < 1} onclick={() => openMove(p)}>Move to another server</Button>
				</span>
				<Button variant="ghost" size="sm" label="Settings for {p.name}" onclick={() => openSettings(p)}>Settings</Button>
				<Button variant="ghost" size="sm" label="Archive {p.name}" onclick={() => setStatus(p, 'archived')}>Archive</Button>
			{:else}
				<Button variant="ghost" size="sm" label="Restore {p.name}" onclick={() => setStatus(p, 'active')}>Restore</Button>
			{/if}
			<Button variant="ghost" size="sm" class="ml-auto" label="Delete {p.name}" onclick={() => (deleting = p)}>Delete</Button>
		</div>
	</li>
{/snippet}

<div class="mx-auto w-full max-w-4xl px-5 py-10 sm:px-8">
	<PageHeader
		title="Projects"
		subtitle="A project keeps its files on one server at a time. Memory is shared across all your servers."
	/>

	<form class="mb-8 rounded-xl border border-border bg-surface p-5" onsubmit={create} autocomplete="off" aria-label="New project">
		<h2 class="mb-4 text-label">New project</h2>
		<div class="grid gap-4 sm:grid-cols-[1fr_16rem_auto] sm:items-end">
			<Input label="Name" bind:value={name} placeholder="Landing page" />
			<Select label="Server" bind:value={serverId} options={serverOptions} />
			<Button type="submit" variant="primary" loading={creating}><Icon name="plus" size={16} /> Create</Button>
		</div>
		{#if error}<p class="mt-3 text-sm text-danger" role="alert">{error}</p>{/if}
	</form>

	{#if !app.dataLoaded}
		<div class="flex justify-center py-20 text-subtle"><Spinner size={18} /></div>
	{:else if app.projects.length === 0}
		<div class="rounded-xl border border-dashed border-border-strong">
			<EmptyState icon="folder" title="No projects yet" body="Create one above to keep a piece of work together on a single server. Chats without a project are quick chats." />
		</div>
	{:else}
		<ul class="grid gap-4 md:grid-cols-2" aria-label="Projects">
			{#each active as p (p.id)}{@render card(p)}{/each}
		</ul>
		{#if archived.length}
			<h2 class="eyebrow mb-3 mt-10">Archived</h2>
			<ul class="grid gap-4 opacity-80 md:grid-cols-2" aria-label="Archived projects">
				{#each archived as p (p.id)}{@render card(p)}{/each}
			</ul>
		{/if}
	{/if}
</div>

<Modal open={!!moving} title="Move {moving?.name ?? 'project'}" description="New tasks for this project will run on the server you choose." width="max-w-md" onclose={() => (moving = null)}>
	{#if moveOptions.length}
		<Select label="Move to" bind:value={moveTo} options={moveOptions} />
	{:else}
		<p class="text-base text-muted">There’s no other online server to move to. <a href="/settings/servers" class="text-accent hover:underline">Add a server</a> first.</p>
	{/if}
	{#if moveError}<p class="mt-3 text-sm text-danger" role="alert">{moveError}</p>{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (moving = null)}>Cancel</Button>
		<Button variant="primary" loading={moveBusy} disabled={!moveTo} onclick={move}>Move project</Button>
	{/snippet}
</Modal>

<Modal open={!!editing} title="{editing?.name ?? 'Project'} settings" width="max-w-md" onclose={() => (editing = null)}>
	<form onsubmit={(e) => { e.preventDefault(); void saveSettings(); }} autocomplete="off">
		<Input
			label="Chats that can run at once"
			type="number"
			bind:value={parallel}
			hint="1 to 32. Different chats in this project work side by side up to this number; messages in one chat still run one at a time."
			error={settingsError}
		/>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={() => (editing = null)}>Cancel</Button>
		<Button variant="primary" loading={settingsBusy} onclick={saveSettings}>Save</Button>
	{/snippet}
</Modal>

<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.name ?? 'project'}?"
	body="The project is removed from Synus. Its chats stay as quick chats, and files on the server are left where they are."
	confirmLabel="Delete project"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
