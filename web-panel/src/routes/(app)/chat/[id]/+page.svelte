<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import { api, ApiError, type FileInfo } from '$lib/api';
	import { resolveRun } from '$lib/state/runtarget';
	import { prefs } from '$lib/state/prefs.svelte';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { sendInThread } from '$lib/state/chat';
	import { toast } from '$lib/state/toast.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import type { SendPayload } from '$lib/api/types';
	import MessageBubble from '$lib/components/MessageBubble.svelte';
	import TaskBlock from '$lib/components/TaskBlock.svelte';
	import PlanLanes from '$lib/components/PlanLanes.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import FileCard from '$lib/components/FileCard.svelte';
	import FilesPanel from '$lib/components/FilesPanel.svelte';
	import TaskAnnouncer from '$lib/components/TaskAnnouncer.svelte';
	import PreviewPanel from '$lib/components/PreviewPanel.svelte';
	import { preview } from '$lib/state/preview.svelte';
	import { autoPreview } from '$lib/util/preview';

	const id = $derived(page.params.id ?? '');
	const thread = $derived(app.threads.find((t) => t.id === id));
	const messages = $derived(live.messages[id] ?? []);
	const tasks = $derived(Object.values(live.tasks).filter((t) => t.thread_id === id));
	const activeTasks = $derived(
		tasks.filter((t) => t.status === 'running' || t.status === 'queued' || t.status === 'waiting')
	);
	const running = $derived(activeTasks.length > 0);
	const project = $derived(app.projects.find((p) => p.id === thread?.project_id));
	// the server the latest task of this chat ran on (falls back to the chat's own server)
	const lastTask = $derived([...tasks].sort((a, b) => Number(b.started_at) - Number(a.started_at))[0]);
	const onCloud = $derived((lastTask?.node_id || thread?.node_id) === 'cloud');
	const node = $derived(app.nodes.find((n) => n.id === (lastTask?.node_id || thread?.node_id)));
	const serverTask = $derived(
		[...tasks]
			.filter((t) => !t.parent_task_id && t.node_id && t.node_id !== 'cloud')
			.sort((a, b) => Number(b.started_at) - Number(a.started_at))[0]
	);
	// a chat that ran on a server stays on it (the cloud is never remembered on a chat): the composer shows a locked server chip
	const threadNodeId = $derived(
		thread?.node_id && thread.node_id !== 'cloud'
			? thread.node_id
			: (serverTask?.node_id ?? null)
	);

	// files: the agent's creations show as download cards under its reply; the panel lists everything
	let loadedFiles = $state<FileInfo[]>([]);
	let filesOpen = $state(false);
	const fileCount = $derived(new Set([...loadedFiles.map((f) => f.id), ...live.filesOfThread(id).map((f) => f.id)]).size);
	const repliedTasks = $derived(new Set(messages.filter((m) => m.role === 'assistant' && m.task_id && m.content.trim()).map((m) => m.task_id!)));
	// A message sent while a task runs joins that task: its timeline shows once, under the first
	// message, and its files once, under its last reply.
	const firstUserOfTask = $derived.by(() => {
		const out = new Map<string, string>();
		for (const m of messages) if (m.role === 'user' && m.task_id && !out.has(m.task_id)) out.set(m.task_id, m.id);
		return out;
	});
	const lastReplyOfTask = $derived.by(() => {
		const out = new Map<string, string>();
		for (const m of messages) if (m.role === 'assistant' && m.task_id && m.content.trim()) out.set(m.task_id, m.id);
		return out;
	});

	// the preview panel belongs to the chat it was opened in
	$effect(() => {
		void id;
		untrack(() => preview.close());
	});
	const previewOpen = $derived(!!preview.file && (!preview.file.thread_id || preview.file.thread_id === id));
	// a web page or SVG the agent creates while you watch this chat opens in the panel by itself
	let seenFiles = new Set<string>();
	let seenThread = '';
	$effect(() => {
		const list = live.filesOfThread(id);
		const threadId = id;
		untrack(() => {
			if (seenThread !== threadId) {
				seenThread = threadId;
				seenFiles = new Set(list.map((f) => f.id));
				return;
			}
			for (const f of list) {
				if (seenFiles.has(f.id)) continue;
				seenFiles.add(f.id);
				const t = f.task_id ? live.tasks[f.task_id] : undefined;
				const active = t && (t.status === 'running' || t.status === 'queued' || t.status === 'waiting');
				if (active && autoPreview(f.name, f.mime)) preview.show(f, { auto: true });
			}
		});
	});

	// tasks not attached to a user message (scheduled / recovered) render at the end.
	// Delegated child tasks render nested under their parent instead.
	const orphanTasks = $derived(
		tasks.filter(
			(t) =>
				!(t.parent_task_id && live.tasks[t.parent_task_id]) &&
				!messages.some((m) => m.role === 'user' && m.task_id === t.id)
		)
	);
	const lastAssistantId = $derived([...messages].reverse().find((m) => m.role === 'assistant')?.id);
	const lastUser = $derived([...messages].reverse().find((m) => m.role === 'user'));

	let loading = $state(true);
	let notFound = $state(false);
	let scroller = $state<HTMLDivElement | null>(null);
	let stick = true;

	async function load(threadId: string) {
		loading = !live.messages[threadId];
		notFound = false;
		void api
			.files(threadId)
			.then((list) => {
				if (id !== threadId) return;
				loadedFiles = list;
				live.mergeFiles(list);
			})
			.catch(() => {});
		try {
			live.mergeMessages(threadId, await api.messages(threadId));
		} catch (e) {
			if (e instanceof ApiError && e.status === 404) notFound = true;
			else toast.err(e);
		} finally {
			loading = false;
		}
	}
	$effect(() => {
		const current = id;
		if (current) untrack(() => void load(current));
		stick = true;
	});

	// Follow the stream unless the reader scrolled up.
	const signature = $derived(
		`${messages.length}:${messages.at(-1)?.content.length ?? 0}:${activeTasks.length}:${activeTasks.map((t) => (live.steps[t.id]?.length ?? 0) + (live.approvals[t.id]?.length ?? 0) + (live.subagents[t.id]?.length ?? 0)).join(',')}`
	);
	$effect(() => {
		void signature;
		if (!stick) return;
		void tick().then(() => scroller?.scrollTo({ top: scroller.scrollHeight, behavior: 'smooth' }));
	});
	function onscroll() {
		if (!scroller) return;
		stick = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 140;
	}

	async function send(p: SendPayload) {
		stick = true;
		return sendInThread(id, p);
	}
	async function stop() {
		await Promise.all(
			activeTasks.map((t) => api.stopTask(t.id).catch((e) => toast.err(e)))
		);
	}
	async function retry() {
		if (!lastUser || running) return;
		// same choice the composer would make (the chat's project keeps its server)
		const run = resolveRun({
			models: app.models,
			secrets: app.secrets,
			nodes: app.nodes,
			pinnedNodeId: project?.node_id ?? null,
			threadNodeId,
			serverPref: prefs.serverId,
			secretId: prefs.secretId,
			model: prefs.model
		});
		stick = true;
		await sendInThread(id, {
			content: lastUser.content,
			nodeId: run.nodeId,
			secretId: run.secretId,
			model: run.model,
			mode: tasks.find((t) => t.id === lastUser.task_id)?.mode ?? 'fast'
		});
	}

	let composer = $state<Composer | null>(null);
	onMount(() => {
		composer?.focus();
		const f = () => composer?.focus();
		window.addEventListener('synus:new-chat', f);
		return () => window.removeEventListener('synus:new-chat', f);
	});
</script>

<svelte:head><title>{thread?.title ?? 'Chat'} · Synus</title></svelte:head>

<div class="flex h-full">
<div class="flex h-full min-w-0 flex-1 flex-col">
	<TaskAnnouncer {tasks} />
	<header class="flex h-10 shrink-0 items-center justify-between gap-3 px-5 md:h-12 md:px-6">
		<h1 class="min-w-0 truncate text-label text-muted">{thread?.title || 'Chat'}</h1>
		<span class="inline-flex shrink-0 items-center gap-3 text-sm text-subtle">
			<button type="button" class="pressable inline-flex h-7 items-center gap-1.5 rounded-full px-2.5 text-muted hover:bg-hover hover:text-fg" data-testid="files-button" onclick={() => (filesOpen = true)}>
				<Icon name="file" size={13} /> Files{#if fileCount}<span class="text-xs text-subtle" data-testid="files-count">{fileCount}</span>{/if}
			</button>
			{#if project}<span class="inline-flex items-center gap-1.5"><Icon name="folder" size={13} /> {project.name}</span>{/if}
			{#if onCloud}
				<span class="hidden items-center gap-2 sm:inline-flex"><Icon name="globe" size={13} /> Synus cloud</span>
			{:else if node}
				<span class="hidden items-center gap-2 sm:inline-flex">
					<Dot state={node.status === 'online' ? 'done' : 'idle'} size={7} label={node.status === 'online' ? 'Server online:' : 'Server offline:'} />
					{node.name}
				</span>
			{/if}
		</span>
	</header>

	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<div bind:this={scroller} {onscroll} tabindex="0" role="region" aria-label="Conversation" class="min-h-0 flex-1 overflow-y-auto">
		<div class="mx-auto w-full max-w-col space-y-7 px-5 pb-10 pt-6">
			{#if loading}
				<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
			{:else if notFound}
				<EmptyState icon="chat" title="Chat not found" body="It may have been deleted. Start a new one from the sidebar." />
			{:else}
				{#each messages as m (m.id)}
					{#if m.role === 'user'}
						<MessageBubble message={m} />
						{#if m.task_id && firstUserOfTask.get(m.task_id) === m.id}
							<TaskBlock taskId={m.task_id} />
							<!-- no reply yet (still running, stopped or failed): show what was created so far -->
							{#if !repliedTasks.has(m.task_id) && (live.files[m.task_id]?.length ?? 0) > 0}
								<div class="space-y-2" data-testid="file-cards">
									{#each live.files[m.task_id] ?? [] as f (f.id)}<FileCard file={f} />{/each}
								</div>
							{/if}
						{/if}
					{:else}
						<MessageBubble
							message={m}
							canRetry={m.id === lastAssistantId && !running}
							onretry={retry}
						/>
						{#if m.task_id && lastReplyOfTask.get(m.task_id) === m.id && (live.files[m.task_id]?.length ?? 0) > 0}
							<div class="space-y-2" data-testid="file-cards">
								{#each live.files[m.task_id] ?? [] as f (f.id)}<FileCard file={f} />{/each}
							</div>
						{/if}
					{/if}
				{/each}
				{#each orphanTasks as t (t.id)}<TaskBlock taskId={t.id} />{/each}
				<PlanLanes threadId={id} />
			{/if}
		</div>
	</div>

	<FilesPanel
		open={filesOpen}
		threadId={id}
		loaded={loadedFiles}
		onclose={() => (filesOpen = false)}
		ondeleted={(fid) => (loadedFiles = loadedFiles.filter((f) => f.id !== fid))}
	/>

	<div class="shrink-0 px-5 pb-4 pt-2">
		<div class="mx-auto w-full max-w-col">
			<Composer
				bind:this={composer}
				projectLocked
				projectId={thread?.project_id ?? null}
				{threadNodeId}
				{running}
				onsend={send}
				onstop={stop}
				placeholder={running ? `Add a message — ${app.agentName} will pick it up` : `Message ${app.agentName}`}
			/>
		</div>
	</div>
</div>
	{#if previewOpen && preview.file}
		<PreviewPanel file={preview.file} onclose={() => preview.close()} />
	{/if}
</div>
