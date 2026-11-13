<script lang="ts">
	import { onMount } from 'svelte';
	import { agentApi, type AgentSession, type AgentSessionMessage } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import { Loader } from './load.svelte';

	let { nodeId }: { nodeId: string } = $props();

	const sessions = new Loader<AgentSession[]>(() => agentApi.sessions(nodeId));
	onMount(() => void sessions.run());

	let open = $state<string | null>(null);
	let messages = $state<Record<string, AgentSessionMessage[] | 'loading' | 'error'>>({});
	let deleting = $state<AgentSession | null>(null);

	const SOURCE: Record<string, string> = { api_server: 'Synus chat', cron: 'Scheduled', telegram: 'Telegram', discord: 'Discord', cli: 'Terminal' };

	async function toggle(s: AgentSession) {
		if (open === s.id) return void (open = null);
		open = s.id;
		if (Array.isArray(messages[s.id])) return;
		messages[s.id] = 'loading';
		try {
			messages[s.id] = await agentApi.sessionMessages(nodeId, s.id);
		} catch (e) {
			messages[s.id] = 'error';
			toast.err(e);
		}
	}

	async function remove() {
		const s = deleting;
		if (!s) return;
		try {
			await agentApi.deleteSession(nodeId, s.id);
			toast.ok('Session deleted from the server.');
			deleting = null;
			if (open === s.id) open = null;
			await sessions.run();
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<section class="space-y-6" aria-labelledby="ses-h">
	<div>
		<h2 id="ses-h" class="text-lg">Sessions</h2>
		<p class="mt-1 text-sm text-muted">Conversations the agent has stored on this server, from Synus chat, scheduled jobs and chat apps.</p>
	</div>
	{#if sessions.loading && !sessions.data}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if sessions.error}
		<AgentNotice error={sessions.error} onretry={() => sessions.run()} />
	{:else if (sessions.data ?? []).length === 0}
		<p class="py-6 text-center text-sm text-subtle">No sessions stored on this server.</p>
	{:else}
		<ul class="divide-y divide-border border-y border-border" aria-label="Agent sessions">
			{#each sessions.data ?? [] as s (s.id)}
				{@const msgs = messages[s.id]}
				<li class="py-3" data-testid="session-row">
					<div class="flex items-center gap-3">
						<button
							type="button"
							class="pressable min-w-0 flex-1 text-left"
							aria-expanded={open === s.id}
							onclick={() => toggle(s)}
						>
							<p class="truncate text-base">{s.title || 'Untitled session'}</p>
							<p class="mt-0.5 flex flex-wrap items-center gap-x-2 text-sm text-subtle">
								{#if s.source}<Badge>{SOURCE[s.source] ?? s.source}</Badge>{/if}
								{#if s.model}<span>{s.model}</span>{/if}
								{#if s.message_count !== undefined}<span>{s.message_count} message{s.message_count === 1 ? '' : 's'}</span>{/if}
								{#if s.last_active}<span>{ago(s.last_active)}</span>{/if}
							</p>
						</button>
						<Button size="sm" variant="ghost" label="Delete session {s.title ?? s.id}" onclick={() => (deleting = s)}>Delete</Button>
					</div>
					{#if open === s.id}
						<div class="mt-3 space-y-2 border-l-2 border-border pl-3" data-testid="session-messages">
							{#if msgs === 'loading'}
								<Spinner size={14} />
							{:else if Array.isArray(msgs)}
								{#each msgs as m, i (i)}
									<p class="whitespace-pre-wrap text-sm"><span class="text-subtle">{m.role === 'user' ? 'You' : m.role === 'assistant' ? 'Agent' : m.role}:</span> {m.content}</p>
								{:else}
									<p class="text-sm text-subtle">No messages.</p>
								{/each}
							{/if}
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>

<ConfirmModal
	open={!!deleting}
	title="Delete this session?"
	body="The agent forgets this conversation on the server. Synus chat threads are not affected."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
