<script lang="ts">
	import { onMount, tick, untrack } from 'svelte';
	import { page } from '$app/state';
	import { api, ApiError } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { live } from '$lib/state/live.svelte';
	import { sendInThread } from '$lib/state/chat';
	import { toast } from '$lib/state/toast.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import type { SendPayload } from '$lib/api/types';
	import MessageBubble from '$lib/components/MessageBubble.svelte';
	import TaskBlock from '$lib/components/TaskBlock.svelte';
	import EmptyState from '$lib/components/EmptyState.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Dot from '$lib/components/Dot.svelte';
	import Icon from '$lib/components/Icon.svelte';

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
	const node = $derived(app.nodes.find((n) => n.id === (lastTask?.node_id || thread?.node_id)));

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
		const sec = app.secrets.find(
			(s) => s.kind === 'model' && app.nodes.some((n) => n.status === 'online' && s.nodes.includes(n.id))
		);
		const meta = (sec?.meta ?? {}) as { default_model?: string };
		stick = true;
		await sendInThread(id, {
			content: lastUser.content,
			nodeId: 'auto',
			secretId: sec?.id ?? '',
			model: meta.default_model ?? '',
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

<div class="flex h-full flex-col">
	<header class="hidden h-12 shrink-0 items-center justify-between px-6 md:flex">
		<h1 class="truncate text-label text-muted">{thread?.title ?? ''}</h1>
		<span class="inline-flex items-center gap-3 text-sm text-subtle">
			{#if project}<span class="inline-flex items-center gap-1.5"><Icon name="folder" size={13} /> {project.name}</span>{/if}
			{#if node}
				<span class="inline-flex items-center gap-2">
					<Dot state={node.status === 'online' ? 'done' : 'idle'} size={7} />
					{node.name}
				</span>
			{/if}
		</span>
	</header>

	<div bind:this={scroller} {onscroll} class="min-h-0 flex-1 overflow-y-auto">
		<div class="mx-auto w-full max-w-col space-y-7 px-5 pb-10 pt-6">
			{#if loading}
				<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
			{:else if notFound}
				<EmptyState icon="chat" title="Chat not found" body="It may have been deleted. Start a new one from the sidebar." />
			{:else}
				{#each messages as m (m.id)}
					{#if m.role === 'user'}
						<MessageBubble message={m} />
						{#if m.task_id}<TaskBlock taskId={m.task_id} />{/if}
					{:else}
						<MessageBubble
							message={m}
							canRetry={m.id === lastAssistantId && !running}
							onretry={retry}
						/>
					{/if}
				{/each}
				{#each orphanTasks as t (t.id)}<TaskBlock taskId={t.id} />{/each}
			{/if}
		</div>
	</div>

	<div class="shrink-0 px-5 pb-4 pt-2">
		<div class="mx-auto w-full max-w-col">
			<Composer
				bind:this={composer}
				projectLocked
				projectId={thread?.project_id ?? null}
				{running}
				onsend={send}
				onstop={stop}
				placeholder={running ? `${app.agentName} is working…` : `Message ${app.agentName}`}
			/>
		</div>
	</div>
</div>
