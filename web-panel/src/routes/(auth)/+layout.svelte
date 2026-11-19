<script lang="ts">
	import Logo from '$lib/components/Logo.svelte';

	let { children } = $props();
</script>

<div class="flex min-h-dvh flex-col">
	<header class="flex h-16 items-center px-6">
		<Logo href="/" size={22} />
	</header>
	<main class="mx-auto flex w-full max-w-[380px] flex-1 flex-col justify-center px-6 pb-24">
		{@render children()}
	</main>
</div>
