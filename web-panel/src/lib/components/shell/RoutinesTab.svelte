<script lang="ts">
	// Right panel "Routines" tab: the bot's live routines (Phase 2, routines/RoutinesTab).
	import type { Bot } from '$lib/api';
	import Routines from '$lib/components/routines/RoutinesTab.svelte';

	interface Props {
		bot: Bot;
		/** a routine id (or 'new') to open in the editor straight away */
		initialOpen?: string;
	}
	let { bot, initialOpen }: Props = $props();
</script>

<div data-testid="routines-tab">
	{#key bot.id}<Routines botId={bot.id} botName={bot.name} {initialOpen} />{/key}
</div>
