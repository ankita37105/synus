<script lang="ts">
	import { page } from '$app/state';
	import MemoryTab from '$lib/components/agent/MemoryTab.svelte';
</script>

<MemoryTab nodeId={page.params.id ?? ''} />
