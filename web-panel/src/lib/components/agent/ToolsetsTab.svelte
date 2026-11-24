<script lang="ts">
	import { onMount } from 'svelte';
	import { agentApi, type AgentToolset } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import { Loader } from './load.svelte';

	let { nodeId }: { nodeId: string } = $props();

	const toolsets = new Loader<AgentToolset[]>(() => agentApi.toolsets(nodeId));
	onMount(() => void toolsets.run());
	let busy = $state<string | null>(null);
	let open = $state<string | null>(null);

	async function toggle(t: AgentToolset, next: boolean) {
		const list = toolsets.data ?? [];
		const disabled = list.filter((x) => (x.name === t.name ? !next : !x.enabled)).map((x) => x.name);
		busy = t.name;
		toolsets.data = list.map((x) => (x.name === t.name ? { ...x, enabled: next } : x));
		try {
			await agentApi.putConfig(nodeId, { disabled_toolsets: disabled });
			toast.ok(`${t.label ?? t.name} ${next ? 'turned on' : 'turned off'}.`);
		} catch (e) {
			toolsets.data = list;
			toast.err(e);
		} finally {
			busy = null;
		}
	}
</script>

<section class="space-y-6" aria-labelledby="tools-h">
	<div>
		<h2 id="tools-h" class="text-lg">Tools</h2>
		<p class="mt-1 text-sm text-muted">Groups of tools the agent may use in chats on this server. Turning one off takes effect on the next message.</p>
	</div>
	{#if toolsets.loading && !toolsets.data}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if toolsets.error}
		<AgentNotice error={toolsets.error} onretry={() => toolsets.run()} />
	{:else}
		<ul class="divide-y divide-border border-y border-border" aria-label="Toolsets">
			{#each toolsets.data ?? [] as t (t.name)}
				<li class="py-3" data-testid="toolset-row" data-name={t.name}>
					<div class="flex items-center gap-4">
						<div class="min-w-0 flex-1">
							<p class="flex flex-wrap items-center gap-2 text-base">
								{t.label ?? t.name}
								{#if t.configured === false}<Badge tone="warn">Needs setup</Badge>{/if}
							</p>
							{#if t.description}<p class="mt-0.5 text-sm text-muted">{t.description}</p>{/if}
							{#if t.tools?.length}
								<button
									type="button"
									class="pressable mt-1 text-sm text-subtle underline-offset-2 hover:text-fg hover:underline"
									aria-expanded={open === t.name}
									onclick={() => (open = open === t.name ? null : t.name)}
								>
									{t.tools.length} tool{t.tools.length === 1 ? '' : 's'}
								</button>
								{#if open === t.name}
									<p class="mt-1 font-mono text-xs text-muted" style="letter-spacing:0">{t.tools.join(', ')}</p>
								{/if}
							{/if}
						</div>
						<Switch
							checked={t.enabled}
							label="{t.enabled ? 'Turn off' : 'Turn on'} {t.label ?? t.name}"
							disabled={busy !== null}
							onchange={(v) => toggle(t, v)}
						/>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</section>
