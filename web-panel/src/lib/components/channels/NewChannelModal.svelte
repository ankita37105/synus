<script lang="ts">
	// "New channel": a name and up to 6 bots (the first picked leads). Creates it through
	// POST /api/channels and hands the new channel to `oncreated`.
	import { untrack } from 'svelte';
	import { channelsApi, CHANNEL_CAP, type Channel } from '$lib/api/channels';
	import { errMessage } from '$lib/api/client';
	import { botDirectory } from '$lib/state/channels.svelte';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';

	interface Props {
		open: boolean;
		onclose: () => void;
		oncreated: (c: Channel) => void;
	}
	let { open, onclose, oncreated }: Props = $props();

	let name = $state('');
	let picked = $state<string[]>([]);
	let busy = $state(false);
	let error = $state('');

	// reset once per opening (untracked: the bot list loading must not wipe what was typed)
	$effect(() => {
		if (!open) return;
		untrack(() => {
			name = '';
			picked = [];
			error = '';
			void botDirectory.load();
		});
	});

	const atCap = $derived(picked.length >= CHANNEL_CAP);
	function toggle(id: string) {
		if (picked.includes(id)) picked = picked.filter((x) => x !== id);
		else if (!atCap) picked = [...picked, id];
	}

	async function create(e?: Event) {
		e?.preventDefault();
		if (!picked.length || busy) return;
		busy = true;
		error = '';
		try {
			const c = await channelsApi.create({ name: name.trim(), bot_ids: picked, lead_bot_id: picked[0] });
			oncreated(c);
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal {open} title="New channel" description="A group chat with up to {CHANNEL_CAP} bots. The first bot you pick answers when nobody is named." {onclose}>
	<form id="new-channel-form" class="space-y-4" onsubmit={create} data-testid="new-channel">
		<Input label="Name" placeholder="Launch week" bind:value={name} />
		<fieldset aria-describedby="new-channel-cap">
			<legend class="text-label text-fg">To:</legend>
			<div class="mt-1.5 flex min-h-11 flex-wrap items-center gap-1.5 rounded-ctl border border-[var(--input-border)] px-2 py-1.5" data-testid="new-channel-to">
				{#each picked as pid, i (pid)}
					{@const b = botDirectory.byId(pid)}
					{#if b}
						<span class="inline-flex h-8 items-center gap-1.5 rounded-full bg-raised pl-1 pr-1 text-sm text-fg coarse:h-11">
							<BotAvatar look={b.look} size={20} />
							<span class="max-w-[9rem] truncate">{b.name}</span>
							{#if i === 0}<span class="text-micro font-medium text-accent">Lead</span>{/if}
							<button
								type="button"
								class="pressable grid h-6 w-6 place-items-center rounded-full text-muted hover:bg-hover hover:text-fg coarse:h-11 coarse:w-11"
								aria-label="Remove {b.name}"
								onclick={() => toggle(pid)}>×</button
							>
						</span>
					{/if}
				{:else}
					<span class="px-1 text-sm text-subtle">Pick bots below</span>
				{/each}
			</div>
			<p class="mt-1.5 text-sm {atCap ? 'text-waiting' : 'text-muted'}" id="new-channel-cap" role="status" data-testid="new-channel-cap">
				{atCap ? `That's the most a channel can hold (${CHANNEL_CAP}).` : `Pick up to ${CHANNEL_CAP}.`}
				<span class="tabular-nums">{picked.length}/{CHANNEL_CAP}</span>
			</p>
			<ul class="mt-2 max-h-72 space-y-0.5 overflow-y-auto">
				{#each botDirectory.list as b (b.id)}
					{@const on = picked.includes(b.id)}
					<li>
						<label
							class="flex min-h-11 cursor-pointer items-center gap-2.5 rounded-ctl px-2.5 py-1.5 text-sm hover:bg-hover {!on && atCap ? 'opacity-50' : ''}"
							data-testid="new-channel-bot"
							data-bot-id={b.id}
						>
							<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" checked={on} disabled={!on && atCap} onchange={() => toggle(b.id)} />
							<BotAvatar look={b.look} size="sm" />
							<span class="min-w-0 flex-1 truncate font-medium text-fg">{b.name}</span>
							<span class="shrink-0 font-mono text-micro text-muted">@{b.handle}</span>
							{#if picked[0] === b.id}<span class="shrink-0 text-micro font-medium text-accent">Lead</span>{/if}
						</label>
					</li>
				{:else}
					<li class="px-2.5 py-2 text-sm text-subtle">Loading your bots…</li>
				{/each}
			</ul>
		</fieldset>
		{#if error}<p class="text-sm text-danger" role="alert" data-testid="new-channel-error">{error}</p>{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} disabled={!picked.length} onclick={() => create()} label="Create channel">Create</Button>
	{/snippet}
</Modal>
