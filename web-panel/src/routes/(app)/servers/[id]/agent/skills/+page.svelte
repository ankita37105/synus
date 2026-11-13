<script lang="ts">
	import { page } from '$app/state';
	import SkillsTab from '$lib/components/agent/SkillsTab.svelte';
</script>

<SkillsTab nodeId={page.params.id ?? ''} />
