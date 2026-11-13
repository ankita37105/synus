<script lang="ts">
	import { onMount } from 'svelte';
	import { agentApi, type AgentMemoryFile } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import Textarea from '$lib/components/Textarea.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import { Loader } from './load.svelte';

	let { nodeId }: { nodeId: string } = $props();

	let drafts = $state<Record<string, string>>({});
	let saving = $state<string | null>(null);
	const files = new Loader<AgentMemoryFile[]>(async () => {
		const list = await agentApi.memory(nodeId);
		drafts = Object.fromEntries(list.map((f) => [f.name, f.content]));
		return list;
	});
	onMount(() => void files.run());

	const TITLES: Record<string, { title: string; body: string }> = {
		'MEMORY.md': { title: 'What the agent remembers', body: 'Notes the agent keeps about this server, your projects and how things are set up.' },
		'USER.md': { title: 'What it knows about you', body: 'Your preferences and details the agent uses in every chat.' }
	};

	async function save(f: AgentMemoryFile) {
		const content = drafts[f.name] ?? '';
		if (f.limit && content.length > f.limit) return toast.err(`${f.name} can hold at most ${f.limit} characters.`);
		saving = f.name;
		try {
			await agentApi.putMemory(nodeId, f.name, content);
			toast.ok(`${f.name} saved.`);
			await files.run();
		} catch (e) {
			toast.err(e);
		} finally {
			saving = null;
		}
	}
</script>

<section class="space-y-8" aria-labelledby="mem-h">
	<div>
		<h2 id="mem-h" class="text-lg">Memory</h2>
		<p class="mt-1 text-sm text-muted">The agent reads these at the start of every chat on this server. Edit them to correct or remove what it remembers.</p>
	</div>
	{#if files.loading && !files.data}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if files.error}
		<AgentNotice error={files.error} onretry={() => files.run()} />
	{:else}
		{#each files.data ?? [] as f (f.name)}
			{@const t = TITLES[f.name]}
			{@const len = (drafts[f.name] ?? '').length}
			<div class="space-y-2" data-testid="memory-{f.name}">
				<div>
					<h3 class="text-base font-medium">{t?.title ?? f.name}</h3>
					<p class="text-sm text-muted">{t?.body ?? ''} <span class="font-mono text-xs" style="letter-spacing:0">{f.name}</span>{#if f.updated_at} · changed {ago(f.updated_at)}{/if}</p>
				</div>
				<Textarea label="{f.name} contents" rows={7} mono bind:value={drafts[f.name]} />
				<div class="flex items-center gap-3">
					<Button variant="primary" size="sm" loading={saving === f.name} disabled={drafts[f.name] === f.content} onclick={() => save(f)}>Save {f.name}</Button>
					{#if f.limit}
						<span class="text-sm {len > f.limit ? 'text-danger' : 'text-subtle'}" aria-live="polite">{len} / {f.limit} characters</span>
					{/if}
				</div>
			</div>
		{/each}
	{/if}
</section>
