<script lang="ts">
	// Kit: BotAvatar (v2 bot identity) and the legacy wrappers. Sample data only.
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import AgentAvatar from '$lib/components/AgentAvatar.svelte';
	import AgentFace from '$lib/components/agents/AgentFace.svelte';
	import { COLORS, SHAPES } from '$lib/bots/look';
	import type { BotLook, BotStatus } from '$lib/bots/types';
	import type { AgentStatus } from '$lib/api/types';

	const statuses: BotStatus[] = ['idle', 'running', 'waiting', 'error', 'offline'];
	const sizes = ['sm', 'md', 'lg'] as const;
	const crew: BotLook[] = [
		{ shape: 'orb', color: 1 },
		{ shape: 'hex', color: 6 },
		{ shape: 'petal', color: 4 },
		{ shape: 'diamond', color: 7 },
		{ shape: 'ring', color: 3 }
	];
	const legacy = ['#2f7bff', '#8b5cf6', '#ec4899', '#f97316', '#eab308', '#22c55e', '#14b8a6', '#a1a1a1'];
	const faceStates: AgentStatus[] = ['queued', 'running', 'waiting', 'paused', 'done', 'failed', 'stopped'];
</script>

{#snippet variants()}
	<div class="flex flex-col gap-6">
		<div>
			<h3 class="meta mb-2">Sizes (sm 24 · md 40 · lg 64 · 18px number)</h3>
			<div class="flex flex-wrap items-end gap-4">
				{#each sizes as s (s)}
					<BotAvatar look={{ shape: 'spark', color: 1 }} size={s} label="Scout, size {s}" />
				{/each}
				<BotAvatar look={{ shape: 'spark', color: 1 }} size={18} label="Scout, 18px" />
			</div>
		</div>
		<div>
			<h3 class="meta mb-2">Status (idle · running · waiting · error · offline) at sm / md / lg</h3>
			{#each sizes as s (s)}
				<div class="mb-3 flex flex-wrap items-center gap-4">
					{#each statuses as st (st)}
						<BotAvatar look={{ shape: 'hex', color: 6 }} size={s} status={st} label="Atlas" />
					{/each}
				</div>
			{/each}
		</div>
		<div>
			<h3 class="meta mb-2">Unread, and unread with status</h3>
			<div class="flex flex-wrap items-center gap-4">
				{#each sizes as s (s)}
					<BotAvatar look={{ shape: 'petal', color: 4 }} size={s} unread label="Fern" />
				{/each}
				<BotAvatar look={{ shape: 'petal', color: 4 }} unread status="waiting" label="Fern" />
				<BotAvatar look={{ shape: 'petal', color: 4 }} unread status="running" label="Fern" />
			</div>
		</div>
		<div>
			<h3 class="meta mb-2">Channel stack: 2 · 3 · 5 members (sm / md / lg), with unread</h3>
			{#each sizes as s (s)}
				<div class="mb-3 flex flex-wrap items-center gap-4">
					<BotAvatar look={crew[0]!} stack={crew.slice(0, 2)} size={s} label="Launch channel, 2 bots" />
					<BotAvatar look={crew[0]!} stack={crew.slice(0, 3)} size={s} label="Ops channel, 3 bots" />
					<BotAvatar look={crew[0]!} stack={crew} size={s} unread label="All hands channel, 5 bots" />
				</div>
			{/each}
		</div>
		<div>
			<h3 class="meta mb-2">On a surface (ring follows --av-cut)</h3>
			<div class="flex items-center gap-4 rounded-card bg-surface p-3" style="--av-cut: var(--surface)">
				<BotAvatar look={{ shape: 'ring', color: 3 }} status="running" unread label="Halo" />
				<BotAvatar look={crew[0]!} stack={crew} label="Team" />
				<BotAvatar look={{ shape: 'diamond', color: 7 }} status="offline" label="Iris" />
			</div>
		</div>
	</div>
{/snippet}

<div class="flex flex-col gap-10">
	<div>
		<h3 class="text-label mb-3">8 shapes × 10 colours (md)</h3>
		<div class="overflow-x-auto">
			<table class="border-separate border-spacing-2 text-meta text-subtle">
				<thead>
					<tr>
						<th></th>
						{#each COLORS as c (c.index)}
							<th class="font-mono font-normal">{c.index} {c.name}</th>
						{/each}
					</tr>
				</thead>
				<tbody>
					{#each SHAPES as shape (shape)}
						<tr>
							<th class="pr-2 text-left font-mono font-normal">{shape}</th>
							{#each COLORS as c (c.index)}
								<td><BotAvatar look={{ shape, color: c.index }} label="{shape} {c.name}" /></td>
							{/each}
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	</div>

	<div class="grid gap-8 lg:grid-cols-[1fr_auto]">
		<div>
			<h3 class="text-label mb-3">Desktop</h3>
			{@render variants()}
		</div>
		<div>
			<h3 class="text-label mb-3">Narrow (375px)</h3>
			<div class="w-[375px] max-w-full rounded-card border border-border p-4">
				{@render variants()}
			</div>
		</div>
	</div>

	<div>
		<h3 class="text-label mb-3">Legacy wrappers</h3>
		<p class="meta mb-2">AgentAvatar with the 8 old hex colours (mapped to the nearest palette entry)</p>
		<div class="mb-4 flex flex-wrap items-center gap-3">
			{#each legacy as color, i (color)}
				<AgentAvatar avatar={{ shape: (['orb', 'square', 'blob', 'spark'] as const)[i % 4]!, color }} size={32} />
			{/each}
		</div>
		<p class="meta mb-2">AgentFace (helper initials) in every state</p>
		<div class="flex flex-wrap items-center gap-3">
			{#each faceStates as st, i (st)}
				<AgentFace id="agent-{i}" name="Agent {i + 1}" status={st} cut="var(--bg)" />
			{/each}
			<AgentFace id="kw" name="Keyword research" status="running" size={40} cut="var(--bg)" />
		</div>
	</div>
</div>
