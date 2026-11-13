<script lang="ts">
	import { page } from '$app/state';
	import ModelConfigTab from '$lib/components/agent/ModelConfigTab.svelte';
</script>

<ModelConfigTab nodeId={page.params.id ?? ''} />
