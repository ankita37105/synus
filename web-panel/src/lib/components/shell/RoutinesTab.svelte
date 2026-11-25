<script lang="ts">
	// Right panel "Routines" tab. Phase 2 (routines) replaces this placeholder with the live
	// RoutineList / RoutineEditor for the bot.
	import type { Bot } from '$lib/api';
	import PanelEmpty from './PanelEmpty.svelte';

	interface Props {
		bot: Bot;
	}
	let { bot }: Props = $props();
</script>

<div data-testid="routines-tab">
	<PanelEmpty icon="clock" line="Routines are coming soon." hint="{bot.name} will be able to check things on a schedule and only post when something needs you." />
</div>
