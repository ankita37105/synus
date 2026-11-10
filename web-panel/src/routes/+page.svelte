<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';

	// The root path has no UI of its own: send users straight to the chat view.
	// Client-side replace avoids leaving "/" in history and works with the
	// static SPA fallback (index.html) when embedded in the nx-hub binary.
	onMount(() => {
		void goto('/dashboard/chat', { replaceState: true });
	});
</script>

<svelte:head>
	<meta http-equiv="refresh" content="0; url=/dashboard/chat" />
</svelte:head>

<div class="redirect" role="status" aria-live="polite">
	<span class="spinner" aria-hidden="true"></span>
	<span>Opening Nexus…</span>
</div>

<style>
	.redirect {
		display: flex;
		flex: 1 1 auto;
		align-items: center;
		justify-content: center;
		gap: var(--sp-3);
		color: var(--text-dim);
		font-size: var(--fs-sm);
	}
	.spinner {
		width: 18px;
		height: 18px;
		border: 2px solid var(--bg-input);
		border-top-color: var(--accent);
		border-radius: var(--r-full);
		animation: spin 0.7s linear infinite;
	}
	@keyframes spin {
		to {
			transform: rotate(360deg);
		}
	}
</style>
