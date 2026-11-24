<script lang="ts">
	// System lines about routines in a chat (message.meta.type):
	//  - routine_created: "Created routine <name>" and, while the routine is still off, an Enable /
	//    Not now choice card (Enable sets enabled:true through PATCH /api/routines/{id}).
	//  - routine_ran: "From routine · <name>", right before the bot message carrying the result.
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import type { Message } from '$lib/api/types';
	import { routineMeta } from '$lib/api/routines';
	import type { ChoiceOption } from '$lib/bots/types';
	import { routinesLive, type RoutineEvent } from '$lib/state/routines.svelte';
	import ChoiceCard, { type ChoiceCardState } from '$lib/components/cards/ChoiceCard.svelte';
	import SystemLine from '$lib/components/cards/SystemLine.svelte';
	import { schedulesText } from './schedule';

	interface Props {
		message: Message;
	}
	let { message }: Props = $props();

	const meta = $derived(routineMeta(message.meta));
	const at = $derived(new Date(typeof message.created_at === 'number' ? message.created_at : Date.parse(message.created_at)).toISOString());
	const name = $derived(meta?.routine_name || 'routine');
	const label = $derived(meta?.type === 'routine_ran' && meta.run_kind === 'test' ? `${name} (test)` : name);

	const OPTIONS: ChoiceOption[] = [
		{ value: 'enable', label: 'Enable', hint: 'Start running it on schedule' },
		{ value: 'later', label: 'Not now', hint: 'Keep it off' }
	];
	const dismissKey = $derived(`synus.routine.later.${meta?.routine_id ?? ''}`);

	// the routine's state now (the meta is only a snapshot from when the line was posted)
	let enabled = $state<boolean | null>(null);
	let gone = $state(false);
	let when = $state('');
	let picked = $state<string | undefined>(undefined);
	let cardState = $state<ChoiceCardState>('open');
	let later = $state(false);

	async function refresh() {
		if (!meta || meta.type !== 'routine_created') return;
		try {
			const r = await api.routine(meta.routine_id);
			enabled = r.enabled;
			when = schedulesText(r.schedules);
		} catch {
			gone = true;
		}
	}
	onMount(() => {
		if (meta?.type !== 'routine_created') return;
		try {
			later = localStorage.getItem(dismissKey) === '1';
		} catch {
			/* private mode */
		}
		enabled = meta.enabled ?? false;
		void refresh();
		return routinesLive.subscribe((e: RoutineEvent) => {
			if (e.kind === 'updated' && e.routine.id === meta.routine_id) {
				enabled = e.routine.enabled;
				when = schedulesText(e.routine.schedules);
			} else if (e.kind === 'deleted' && e.id === meta.routine_id) gone = true;
		});
	});

	async function pick(value: string) {
		if (!meta) return;
		if (value === 'enable') {
			const r = await api.setRoutineEnabled(meta.routine_id, true);
			enabled = r.enabled;
		} else {
			later = true;
			try {
				localStorage.setItem(dismissKey, '1');
			} catch {
				/* ignore */
			}
		}
	}

	// off and not dismissed: ask. Once answered the card stays as a one-line receipt.
	const showCard = $derived(!gone && (picked !== undefined || (enabled === false && !later)));
</script>

{#if meta?.type === 'routine_created'}
	<div class="flex flex-col gap-2" data-testid="routine-created" data-routine={meta.routine_id}>
		<SystemLine kind="routine_created" text={name} {at} />
		{#if showCard}
			<div class="mx-auto w-full max-w-[560px] px-1">
				<ChoiceCard
					title="Turn on “{name}”?"
					subtitle={when ? `It runs ${when.charAt(0).toLowerCase()}${when.slice(1)}. It is off until you enable it.` : 'It is off until you enable it.'}
					options={OPTIONS}
					bind:picked
					bind:state={cardState}
					onpick={pick}
					compact
				/>
			</div>
		{/if}
	</div>
{:else if meta?.type === 'routine_ran'}
	<SystemLine kind="routine_ran" text={label} {at} />
{:else}
	<p class="text-center text-sm text-subtle">{message.content}</p>
{/if}
