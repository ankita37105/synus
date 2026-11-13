<script lang="ts">
	import { page } from '$app/state';
	import ToolsetsTab from '$lib/components/agent/ToolsetsTab.svelte';
</script>

<ToolsetsTab nodeId={page.params.id ?? ''} />
