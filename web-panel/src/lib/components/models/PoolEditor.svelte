<script lang="ts">
	// Create or edit a load-balancing group (a "pool"): name, strategy, keys with models, advanced limits.
	import { untrack } from 'svelte';
	import { ApiError } from '$lib/api/client';
	import {
		MAX_MEMBERS,
		STRATEGIES,
		draftFromPool,
		newDraft,
		newMember,
		poolsApi,
		toInput,
		validateDraft,
		modelsForKey,
		type Pool,
		type PoolDraft,
		type PoolStrategy
	} from '$lib/api/pools';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from '../Modal.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Select from '../Select.svelte';
	import Icon from '../Icon.svelte';
	import MemberRow from './MemberRow.svelte';
	import { poolsState } from './poolsState.svelte';

	interface Props {
		open: boolean;
		/** the group to edit; null = a new one */
		pool?: Pool | null;
		onclose: () => void;
		onsaved?: (p: Pool) => void;
	}
	let { open, pool = null, onclose, onsaved }: Props = $props();

	const keys = $derived(app.secrets.filter((s) => s.kind === 'model'));
	let draft = $state<PoolDraft>(newDraft());
	let submitted = $state(false);
	let busy = $state(false);
	let serverError = $state('');
	let serverAliasError = $state('');

	// a fresh form every time the window opens
	$effect(() => {
		if (!open) return;
		untrack(() => {
			draft = pool ? draftFromPool(pool) : newDraft();
			if (!pool && keys.length) addMember();
			submitted = false;
			serverError = '';
			serverAliasError = '';
		});
	});

	const taken = $derived(poolsState.pools.filter((p) => p.id !== pool?.id).map((p) => p.alias.toLowerCase()));
	const check = $derived(validateDraft(draft, taken));
	const aliasError = $derived(serverAliasError || (draft.alias.trim() || submitted ? check.errors.alias : undefined));
	const strat = $derived(STRATEGIES.find((s) => s.value === draft.strategy));
	const lockedOnly = $derived(draft.members.some((m) => keys.find((k) => k.id === m.secret_id) && (keys.find((k) => k.id === m.secret_id)!.meta as { storage?: string }).storage !== 'hub'));

	function addMember() {
		// prefer a key that is not in the group yet
		const used = new Set(draft.members.map((m) => m.secret_id));
		const k = keys.find((x) => !used.has(x.id)) ?? keys[0];
		if (!k) return;
		draft.members.push(newMember(k.id, modelsForKey(k, app.models)[0] ?? ''));
	}
	function move(i: number, dir: -1 | 1) {
		const j = i + dir;
		if (j < 0 || j >= draft.members.length) return;
		const l = [...draft.members];
		[l[i], l[j]] = [l[j]!, l[i]!];
		draft.members = l;
	}
	const nameOf = (id: string) => keys.find((k) => k.id === id)?.label ?? 'key';

	async function save(e?: SubmitEvent) {
		e?.preventDefault();
		submitted = true;
		serverError = '';
		serverAliasError = '';
		if (!check.ok) return;
		busy = true;
		try {
			const body = toInput(draft);
			const saved = pool ? await poolsApi.update(pool.id, body) : await poolsApi.create(body);
			poolsState.upsert(saved);
			await Promise.allSettled([app.refreshModels(), poolsState.refreshHealth([saved.id])]);
			toast.ok(pool ? `Group ${saved.alias} saved.` : `Group ${saved.alias} created. Pick it as the model in a chat.`);
			onsaved?.(saved);
			onclose();
		} catch (err) {
			const code = err instanceof ApiError ? err.code : '';
			const msg = err instanceof Error ? err.message : 'Could not save the group.';
			if (code === 'alias_taken' || code === 'invalid_alias' || code === 'alias_reserved') serverAliasError = msg;
			else serverError = msg;
		} finally {
			busy = false;
		}
	}
</script>

<Modal {open} title={pool ? `Edit ${pool.alias}` : 'New load-balancing group'} description="Group keys from several providers under one name. Synus spreads requests and switches automatically when one is rate-limited or down." width="max-w-2xl" {onclose}>
	<form id="pool-form" class="space-y-5 pb-2" onsubmit={save} autocomplete="off" novalidate>
		<Input label="Name" bind:value={draft.alias} placeholder="smart" mono error={aliasError} hint={aliasError ? undefined : 'You will pick this name as the model in a chat. Lowercase letters, numbers, dots and dashes.'} />

		<div class="space-y-1.5">
			<Select
				label="How to share requests"
				value={draft.strategy}
				onchange={(v) => (draft.strategy = v as PoolStrategy)}
				options={STRATEGIES.map((s) => ({ value: s.value, label: s.label }))}
				hint={strat?.hint}
			/>
		</div>

		<div class="space-y-3">
			<div class="flex items-end justify-between gap-3">
				<p class="label">Keys in this group</p>
				<Button variant="secondary" size="sm" disabled={keys.length === 0 || draft.members.length >= MAX_MEMBERS} onclick={addMember}><Icon name="plus" size={14} /> Add a key</Button>
			</div>
			{#if keys.length === 0}
				<p class="rounded-lg border border-dashed border-border-strong px-4 py-5 text-center text-sm text-muted">Add a provider key first, then come back to group it.</p>
			{/if}
			{#each draft.members as _m, i (draft.members[i]!.key)}
				<MemberRow
					bind:member={draft.members[i]!}
					strategy={draft.strategy}
					{keys}
					models={app.models}
					index={i}
					count={draft.members.length}
					error={submitted ? check.errors.member[draft.members[i]!.key] : undefined}
					onremove={() => (draft.members = draft.members.filter((_, j) => j !== i))}
					onmove={(d) => move(i, d)}
				/>
			{/each}
			{#if submitted && check.errors.members}<p class="text-sm text-danger" role="alert">{check.errors.members}</p>{/if}
			{#if draft.members.length === 1 && keys.length > 1}<p class="text-sm text-subtle">With one key there is nothing to switch to. Add another key from a different provider for backup.</p>{/if}
			{#if lockedOnly}<p class="text-sm text-subtle">A key locked to your server only works for chats that run on that server.</p>{/if}
		</div>

		<details class="group rounded-lg border border-border" data-testid="pool-advanced">
			<summary class="pressable flex cursor-pointer list-none items-center justify-between gap-2 px-3 py-2.5 text-label">
				<span>Advanced</span>
				<Icon name="chevron-down" size={14} class="text-subtle transition-transform group-open:rotate-180" />
			</summary>
			<div class="space-y-4 border-t border-border p-3">
				<div class="grid gap-4 sm:grid-cols-2">
					<Input label="Failures before pausing a key" bind:value={draft.allowed_fails} mono hint="Errors in a row (not rate limits). 1 to 100." />
					<Input label="Pause time (seconds)" bind:value={draft.cooldown_s} mono hint="How long a paused key rests. 1 to 3600." />
				</div>
				{#if check.errors.advanced}<p class="text-sm text-danger" role="alert">{check.errors.advanced}</p>{/if}
				{#if draft.members.length}
					<div class="space-y-2">
						<p class="label">Limits per key (optional)</p>
						{#each draft.members as m (m.key)}
							<div class="grid items-end gap-3 sm:grid-cols-[1fr_8rem_8rem]">
								<p class="truncate text-sm text-muted">{nameOf(m.secret_id)} <span class="font-mono text-xs text-subtle">· {m.model}</span></p>
								<Input label="Requests / min" bind:value={m.rpm_limit} placeholder="no limit" mono />
								<Input label="Tokens / min" bind:value={m.tpm_limit} placeholder="no limit" mono />
							</div>
						{/each}
					</div>
				{/if}
			</div>
		</details>

		{#if serverError}<p class="text-sm text-danger" role="alert">{serverError}</p>{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} onclick={() => void save()}>{pool ? 'Save group' : 'Create group'}</Button>
	{/snippet}
</Modal>
