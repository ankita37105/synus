<script lang="ts">
	let { children } = $props();
</script>

<div class="flex min-h-dvh flex-col">
	<header class="flex h-16 items-center px-6">
		<a href="/" class="flex items-center gap-2.5" aria-label="Synus home">
			<span class="h-2.5 w-2.5 rounded-full bg-accent"></span>
			<span class="text-[17px] font-semibold tracking-tight">Synus</span>
		</a>
	</header>
	<main class="mx-auto flex w-full max-w-[380px] flex-1 flex-col justify-center px-6 pb-24">
		{@render children()}
	</main>
</div>
