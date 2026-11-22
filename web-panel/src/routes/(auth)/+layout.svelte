<script lang="ts">
	import Logo from '$lib/components/Logo.svelte';

	let { children } = $props();
</script>

<!-- One calm, centered column: the mark, the heading, the form. Nothing else competes. -->
<div class="flex min-h-dvh flex-col bg-bg">
	<main class="mx-auto flex w-full max-w-[360px] flex-1 flex-col justify-center px-6 py-16">
		<div class="mb-8 flex justify-center text-fg">
			<Logo href="/" size={28} markOnly />
		</div>
		<div class="rise">
			{@render children()}
		</div>
	</main>
	<footer class="flex justify-center gap-4 pb-6 text-xs text-subtle">
		<a href="/terms" class="rounded-sm hover:text-fg">Terms</a>
		<a href="/privacy" class="rounded-sm hover:text-fg">Privacy</a>
	</footer>
</div>
