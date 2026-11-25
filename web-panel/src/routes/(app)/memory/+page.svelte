<script lang="ts">
	// Shared memory: what every agent on every server knows about you and your work
	// (docs/autonomy-contract.md 7.5). Search, filter by kind / project / server, delete, and open an
	// entity to see its neighbours and the memories about it.
	import { onDestroy, onMount } from 'svelte';
	import { api, MEMORY_KINDS, type MemEntity, type Memory, type MemoryGraph, type MemoryKind } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import MemoryList, { KIND_LABEL } from '$lib/components/memory/MemoryList.svelte';
	import EntityChips from '$lib/components/memory/EntityChips.svelte';
	import NeighbourGraph from '$lib/components/memory/NeighbourGraph.svelte';

	let q = $state('');
	let kind = $state<MemoryKind | ''>('');
	let project = $state('');
	let server = $state('');
	// whose memory: everything, only the shared one, or one bot's own (Phase 4)
	let owner = $state<'' | 'shared' | `bot:${string}`>('');
	let bots = $state<{ id: string; name: string }[]>([]);
	const botName = (id: string) => bots.find((b) => b.id === id)?.name;

	let memories = $state<Memory[]>([]);
	let entities = $state<MemEntity[]>([]);
	let loading = $state(true);
	let loaded = $state(false);

	let graph = $state<MemoryGraph | null>(null);
	let graphLoading = $state(false);

	// id -> name for the server and project filters: the app's lists plus whatever the results name
	let seenServers = $state<Record<string, string>>({});
	let seenProjects = $state<Record<string, string>>({});
	const serverName = (id: string) => app.nodes.find((n) => n.id === id)?.name ?? seenServers[id];
	const projectName = (id: string) => app.projects.find((p) => p.id === id)?.name ?? seenProjects[id];
	const serverOpts = $derived(Object.keys(seenServers).map((id) => ({ id, name: serverName(id) ?? id })));
	const projectOpts = $derived(Object.keys(seenProjects).map((id) => ({ id, name: projectName(id) ?? id })));

	function remember(list: Memory[]) {
		const s = { ...seenServers };
		const p = { ...seenProjects };
		for (const m of list) {
			if (m.node_id && !s[m.node_id]) s[m.node_id] = m.node_name || m.node_id;
			if (m.project_id && !p[m.project_id]) p[m.project_id] = m.project_name || m.project_id;
		}
		seenServers = s;
		seenProjects = p;
	}

	let seq = 0;
	async function load() {
		const mine = ++seq;
		loading = true;
		try {
			const [ms, es] = await Promise.all([api.memory(q, { kind, project, server, ...(owner === 'shared' ? { scope: 'shared' as const } : owner ? { bot: owner.slice(4), scope: 'bot' as const } : {}) }), api.memoryEntities(q)]);
			if (mine !== seq) return;
			memories = ms;
			entities = es;
			remember(ms);
			loaded = true;
		} catch (e) {
			if (mine === seq) toast.err(e);
		} finally {
			if (mine === seq) loading = false;
		}
	}

	let debounce: ReturnType<typeof setTimeout> | null = null;
	function onsearch() {
		if (debounce) clearTimeout(debounce);
		debounce = setTimeout(load, 250);
	}
	onMount(() => {
		void load();
		// the bot list only feeds the "Whose" filter and the names on the chips; the page works without it
		api.botNames().then((b) => (bots = b)).catch(() => {});
	});
	onDestroy(() => debounce && clearTimeout(debounce));

	function setOwner(o: typeof owner) {
		owner = owner === o ? '' : o;
		void load();
	}
	function setKind(k: MemoryKind | '') {
		kind = kind === k ? '' : k;
		void load();
	}
	function setProject(id: string) {
		project = project === id ? '' : id;
		void load();
	}
	function setServer(id: string) {
		server = server === id ? '' : id;
		void load();
	}

	async function openEntity(e: MemEntity) {
		if (graph?.entity?.id === e.id) {
			graph = null;
			return;
		}
		graphLoading = true;
		try {
			graph = await api.memoryGraph(e.id);
			remember(graph.memories);
		} catch (err) {
			toast.err(err);
		} finally {
			graphLoading = false;
		}
	}

	async function remove(m: Memory) {
		try {
			await api.deleteMemory(m.id);
			memories = memories.filter((x) => x.id !== m.id);
			if (graph) graph = { ...graph, memories: graph.memories.filter((x) => x.id !== m.id) };
			toast.ok('Memory deleted');
		} catch (e) {
			toast.err(e);
		}
	}

	const filtered = $derived(!!(q.trim() || kind || project || server || owner));
</script>

<svelte:head><title>Memory · Synus</title></svelte:head>

<div class="mx-auto w-full max-w-3xl px-5 py-10 sm:px-8">
	<PageHeader
		title="Memory"
		subtitle="One memory shared by every agent on every server. They read it before they act and add to it while they work."
	/>

	<label class="relative block">
		<span class="sr-only">Search memory</span>
		<span class="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-subtle"><Icon name="search" size={16} /></span>
		<input
			type="search"
			class="h-11 w-full rounded-full border border-border-strong bg-surface pl-10 pr-4 text-base text-fg placeholder:text-subtle focus:border-accent focus:outline-none focus:ring-2 focus:ring-accent-soft"
			placeholder="Search what your agents remember"
			bind:value={q}
			oninput={onsearch}
			data-testid="memory-search"
		/>
	</label>

	<div class="mt-4 space-y-2" data-testid="memory-filters">
		<div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="Kind">
			<button type="button" class="chip pressable" aria-pressed={kind === ''} onclick={() => setKind('')}>All</button>
			{#each MEMORY_KINDS as k (k)}
				<button type="button" class="chip pressable" aria-pressed={kind === k} onclick={() => setKind(k)} data-testid="kind-{k}">
					{KIND_LABEL[k]}
				</button>
			{/each}
		</div>
		<div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="Whose memory" data-testid="memory-owner">
			<span class="meta mr-1">Whose</span>
			<button type="button" class="chip pressable" aria-pressed={owner === ''} onclick={() => setOwner('')} data-testid="memory-owner-all">All</button>
			<button type="button" class="chip pressable" aria-pressed={owner === 'shared'} onclick={() => setOwner('shared')} data-testid="memory-owner-shared">Shared</button>
			{#each bots as b (b.id)}
				<button type="button" class="chip pressable" aria-pressed={owner === `bot:${b.id}`} onclick={() => setOwner(`bot:${b.id}`)} data-testid="memory-owner-bot-{b.id}">{b.name}</button>
			{/each}
		</div>
		{#if projectOpts.length > 1 || project}
			<div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="Project">
				<span class="meta mr-1">Project</span>
				{#each projectOpts as p (p.id)}
					<button type="button" class="chip pressable" aria-pressed={project === p.id} onclick={() => setProject(p.id)}>
						<Icon name="folder" size={13} />{p.name}
					</button>
				{/each}
			</div>
		{/if}
		{#if serverOpts.length > 1 || server}
			<div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="Server">
				<span class="meta mr-1">Server</span>
				{#each serverOpts as s (s.id)}
					<button type="button" class="chip pressable" aria-pressed={server === s.id} onclick={() => setServer(s.id)}>
						<Icon name="server" size={13} />{s.name}
					</button>
				{/each}
			</div>
		{/if}
	</div>

	{#if entities.length}
		<section class="mt-8" aria-labelledby="mem-entities">
			<h2 id="mem-entities" class="meta mb-2">Things your agents know about</h2>
			<EntityChips {entities} selected={graph?.entity?.id ?? null} onselect={openEntity} />
		</section>
	{/if}

	{#if graphLoading && !graph}
		<div class="mt-6 flex justify-center"><Spinner /></div>
	{:else if graph?.entity}
		{@const e = graph.entity}
		<section class="rise mt-6 rounded-lg border border-border p-4" data-testid="entity-panel" aria-labelledby="mem-entity-title">
			<div class="mb-3 flex items-start gap-3">
				<div class="min-w-0 flex-1">
					<h2 id="mem-entity-title" class="text-base font-semibold text-fg">{e.name} <span class="meta ml-1">{e.type}</span></h2>
					{#if e.summary}<p class="mt-0.5 text-sm text-muted">{e.summary}</p>{/if}
				</div>
				<button
					type="button"
					class="pressable inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg"
					aria-label="Close"
					onclick={() => (graph = null)}
				>
					<Icon name="x" size={16} />
				</button>
			</div>
			<NeighbourGraph entity={e} entities={graph.entities} edges={graph.edges} onselect={openEntity} />
			<h3 class="meta mt-4">{graph.memories.length} {graph.memories.length === 1 ? 'memory' : 'memories'} about {e.name}</h3>
			{#if graph.memories.length}
				<MemoryList memories={graph.memories} {serverName} {projectName} {botName} ondelete={remove} />
			{/if}
		</section>
	{/if}

	<section class="mt-8" aria-labelledby="mem-results">
		<div class="mb-1 flex items-center gap-2">
			<h2 id="mem-results" class="meta">
				{#if loaded}{memories.length} {memories.length === 1 ? 'memory' : 'memories'}{:else}Memories{/if}
			</h2>
			{#if loading}<Spinner size={12} />{/if}
		</div>
		{#if loaded && memories.length === 0}
			{#if filtered}
				<EmptyState icon="search" title="Nothing matches" body="Try other words or clear a filter." />
			{:else}
				<EmptyState
					icon="archive"
					title="Nothing remembered yet"
					body="As your agents work, the facts, decisions and results they find show up here."
				/>
			{/if}
		{:else}
			<MemoryList {memories} {serverName} {projectName} {botName} ondelete={remove} />
		{/if}
	</section>
</div>
