<script lang="ts">
	import { onMount } from 'svelte';
	import { agentApi, type AgentSkill } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import { Loader } from './load.svelte';

	let { nodeId }: { nodeId: string } = $props();

	const skills = new Loader<AgentSkill[]>(() => agentApi.skills(nodeId));
	onMount(() => void skills.run());

	let filter = $state('');
	let installName = $state('');
	let installError = $state('');
	let installing = $state(false);
	let removing = $state<AgentSkill | null>(null);

	const shown = $derived(
		(skills.data ?? []).filter((s) => {
			const q = filter.trim().toLowerCase();
			return !q || s.name.toLowerCase().includes(q) || (s.description ?? '').toLowerCase().includes(q) || (s.category ?? '').toLowerCase().includes(q);
		})
	);

	async function install(e: SubmitEvent) {
		e.preventDefault();
		const name = installName.trim();
		installError = '';
		if (!name) return void (installError = 'Enter the name of a skill.');
		if (!/^[a-z0-9][a-z0-9._-]{0,127}$/i.test(name)) return void (installError = 'Skill names use letters, numbers, dots, dashes and underscores.');
		installing = true;
		try {
			const r = await agentApi.installSkill(nodeId, name);
			toast.ok(r?.queued ? `Installing ${name}. It shows up here when it is ready.` : `Installed ${name}.`);
			installName = '';
			await skills.run();
		} catch (err) {
			installError = errMessage(err);
		} finally {
			installing = false;
		}
	}

	async function remove() {
		const s = removing;
		if (!s) return;
		try {
			await agentApi.removeSkill(nodeId, s.name);
			toast.ok(`Removed ${s.name}.`);
			removing = null;
			await skills.run();
		} catch (err) {
			toast.err(err);
		}
	}
</script>

<section class="space-y-6" aria-labelledby="skills-h">
	<div>
		<h2 id="skills-h" class="text-lg">Skills</h2>
		<p class="mt-1 text-sm text-muted">Instructions your agent can load for a kind of task. Install more from the Synus skill hub by name.</p>
	</div>

	<form class="flex items-end gap-2" onsubmit={install} aria-label="Install a skill">
		<Input class="flex-1" label="Install a skill" placeholder="for example cold-email-sequence" bind:value={installName} error={installError} mono />
		<Button type="submit" loading={installing} class={installError ? 'mb-6' : ''}>Install</Button>
	</form>

	{#if skills.loading && !skills.data}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if skills.error}
		<AgentNotice error={skills.error} onretry={() => skills.run()} />
	{:else}
		<Input label="Filter skills" placeholder="Search by name or category" bind:value={filter} />
		{#if shown.length === 0}
			<p class="py-6 text-center text-sm text-subtle">{(skills.data ?? []).length === 0 ? 'No skills installed.' : 'No skill matches.'}</p>
		{:else}
			<ul class="divide-y divide-border border-y border-border" aria-label="Installed skills">
				{#each shown as s (s.name)}
					<li class="flex items-center gap-4 py-3" data-testid="skill-row" data-name={s.name}>
						<div class="min-w-0 flex-1">
							<p class="flex flex-wrap items-center gap-2">
								<span class="truncate font-mono text-sm" style="letter-spacing:0">{s.name}</span>
								{#if s.category}<Badge>{s.category}</Badge>{/if}
								{#if s.enabled === false}<Badge tone="warn">Off</Badge>{/if}
							</p>
							{#if s.description}<p class="mt-0.5 text-sm text-muted">{s.description}</p>{/if}
						</div>
						<Button size="sm" variant="ghost" label="Remove {s.name}" onclick={() => (removing = s)}>Remove</Button>
					</li>
				{/each}
			</ul>
		{/if}
	{/if}
</section>

<ConfirmModal
	open={!!removing}
	title="Remove {removing?.name ?? 'skill'}?"
	body="The agent on this server will stop using it. You can install it again later."
	confirmLabel="Remove"
	danger
	onconfirm={remove}
	onclose={() => (removing = null)}
/>
