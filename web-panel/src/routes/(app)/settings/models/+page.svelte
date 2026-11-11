<script lang="ts">
	import SecretList from '$lib/components/SecretList.svelte';
	import ModelKeyForm from '$lib/components/ModelKeyForm.svelte';
</script>

<svelte:head><title>Models · Synus</title></svelte:head>

<section>
	<h2 class="text-label">Model keys</h2>
	<p class="mb-5 mt-1 max-w-xl text-sm text-muted">
		Bring your own key from any provider. You can use it on Synus right away, with no server, or lock it to your own server so only that server can unlock it. Synus itself is free.
	</p>
	<SecretList kind="model" empty="No model keys yet. Add one below to start chatting." />
</section>

<section class="mt-12">
	<h2 class="mb-5 text-label">Add a key</h2>
	<ModelKeyForm />
</section>
