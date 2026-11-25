<script lang="ts">
	// Kit: the live RoutinesTab (list -> editor with run history and webhook triggers) and the
	// bot usage chip, against the mock hub. Signs a demo account in when nobody is logged in.
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import { MOCK, request } from '$lib/api/client';
	import type { BotUsage } from '$lib/bots/types';
	import RoutinesTab from '$lib/components/routines/RoutinesTab.svelte';
	import BotSettings from '$lib/components/bots/settings/BotSettings.svelte';
	import RoutineSystemLine from '$lib/components/routines/RoutineSystemLine.svelte';
	import type { BotDetail } from '$lib/bots/types';
	import type { Message } from '$lib/api/types';

	let ready = $state(false);
	let usage = $state<BotUsage | null>(null);
	let createdId = $state('');

	const bot: BotDetail = {
		id: 'bot_main',
		name: 'Synus',
		look: { shape: 'orb', color: 1 },
		status: 'idle',
		instructions: 'Helps with everyday work.',
		notify: true,
		memoryPolicy: 'shared+private',
		reviewer: 'off',
		spendCents: 420
	};

	onMount(async () => {
		if (!MOCK) return;
		try {
			await request('/api/me', { anonymous: true });
		} catch {
			try {
				await api.register({ email: 'kit@synus.test', password: 'kit-demo-pass-123', name: 'Kit' });
			} catch {
				await api.login({ email: 'kit@synus.test', password: 'kit-demo-pass-123' });
			}
		}
		ready = true;
		usage = await api.botUsage('bot_main', 7).catch(() => null);
		const have = await api.routines('bot_kit').catch(() => []);
		const r = have[0] ?? (await api.createRoutine('bot_kit', { name: 'Kit sample', instruction: 'Sample.', schedules: [{ cron: '0 7 * * *' }], enabled: false }).catch(() => null));
		createdId = r?.id ?? '';
	});

	const created = $derived<Message | null>(
		createdId
			? {
					id: 'kit-m1',
					thread_id: 'kit',
					role: 'system',
					content: 'Created routine “Kit sample”',
					created_at: Date.now(),
					meta: { type: 'routine_created', routine_id: createdId, routine_name: 'Kit sample', bot_id: 'bot_kit', enabled: false }
				}
			: null
	);
</script>

{#if !MOCK}
	<p class="text-sm text-subtle">Needs the mock hub: run <code>npm run dev:mock</code>.</p>
{:else if !ready}
	<p class="text-sm text-subtle">Signing in to the mock hub…</p>
{:else}
	<div class="grid gap-8 lg:grid-cols-[360px_1fr]">
		<div class="flex flex-col gap-2">
			<p class="meta">RoutinesTab (mock hub, default bot)</p>
			<div class="w-panel max-w-full rounded-lg border border-border bg-sidebar p-1" data-testid="kit-routines-tab">
				<RoutinesTab botId="bot_main" botName="Synus" />
			</div>
		</div>
		<div class="flex flex-col gap-6">
			<div class="flex flex-col gap-2">
				<p class="meta">Chat line: bot-made routine, with the Enable card</p>
				{#if created}<RoutineSystemLine message={created} />{/if}
			</div>
			<div class="flex flex-col gap-2">
				<p class="meta">BotSettings with the usage chip</p>
				<div class="w-panel max-w-full rounded-lg border border-border bg-sidebar p-1">
					<BotSettings {bot} {usage} />
				</div>
			</div>
		</div>
	</div>
{/if}
