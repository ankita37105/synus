<script lang="ts">
	import { page } from '$app/state';
	import { app } from '$lib/state/app.svelte';
	import GatewayTab from '$lib/components/agent/GatewayTab.svelte';
	const node = $derived(app.nodes.find((n) => n.id === page.params.id));
</script>

{#if node}<GatewayTab {node} />{/if}
