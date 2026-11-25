<script lang="ts">
	// Right panel "Routines" tab: the bot's live routines (Phase 2, routines/RoutinesTab).
	import type { Bot } from '$lib/api';
	import Routines from '$lib/components/routines/RoutinesTab.svelte';

	interface Props {
		bot: Bot;
	}
	let { bot }: Props = $props();
</script>

<div data-testid="routines-tab">
	{#key bot.id}<Routines botId={bot.id} botName={bot.name} />{/key}
</div>
