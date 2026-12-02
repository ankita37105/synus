<script lang="ts">
	// Archived bots live here, not in the sidebar. Restore puts a bot back where it was (its project
	// or folder is kept while it is archived).
	import { onMount } from 'svelte';
	import { app } from '$lib/state/app.svelte';
	import { bots, botLook } from '$lib/state/bots.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import type { Bot } from '$lib/api/types';
	import BotAvatar from '../../bots/BotAvatar.svelte';
	import SettingsSection from '../SettingsSection.svelte';

	let loading = $state(true);
	let restoring = $state<string | null>(null);

	onMount(async () => {
		await bots.loadArchived();
		loading = false;
	});

	const where = (b: Bot) => {
		const p = b.project_id ? app.projects.find((x) => x.id === b.project_id) : undefined;
		return p ? `Project ${p.name}` : '';
	};

	async function restore(b: Bot) {
		restoring = b.id;
		try {
			await bots.restore(b.id);
			toast.ok(`${b.name} is back in your sidebar`);
		} catch (err) {
			toast.err(err);
		} finally {
			restoring = null;
		}
	}
</script>

<SettingsSection
	id="bots-archived"
	testid="archived-bots"
	title="Archived bots"
	description="Bots you archived, or that were archived when they were no longer needed. Restore one to use it again."
>
	{#if bots.archived.length}
		<ul role="list" class="flex flex-col gap-px" data-testid="archived-bots-list">
			{#each bots.archived as b (b.id)}
				<li class="flex items-center gap-2.5 rounded-card px-2 py-1.5" data-testid="archived-bot-row" data-bot-id={b.id}>
					<BotAvatar look={botLook(b)} size="sm" class="shrink-0 opacity-60" />
					<span class="min-w-0 flex-1">
						<span class="block truncate text-sm text-muted">{b.name}</span>
						{#if where(b)}<span class="block truncate text-meta text-subtle">{where(b)}</span>{/if}
					</span>
					<button
						type="button"
						class="pressable h-8 shrink-0 rounded-full px-3 text-sm text-accent hover:bg-hover disabled:opacity-50 [@media(pointer:coarse)]:h-11"
						disabled={restoring === b.id}
						aria-label="Restore {b.name}"
						data-testid="restore-bot"
						onclick={() => restore(b)}>Restore</button
					>
				</li>
			{/each}
		</ul>
	{:else if loading}
		<p class="text-sm text-subtle">Loading…</p>
	{:else}
		<p class="text-sm text-subtle" data-testid="archived-bots-empty">No archived bots.</p>
	{/if}
</SettingsSection>
