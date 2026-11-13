<script lang="ts">
	import { page } from '$app/state';
	import SessionsTab from '$lib/components/agent/SessionsTab.svelte';
</script>

<SessionsTab nodeId={page.params.id ?? ''} />
