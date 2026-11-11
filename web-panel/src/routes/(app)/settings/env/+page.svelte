<script lang="ts">
	import SecretList from '$lib/components/SecretList.svelte';
	import EnvForm from '$lib/components/EnvForm.svelte';
</script>

<svelte:head><title>Env vault · Synus</title></svelte:head>

<section>
	<h2 class="text-label">Website logins</h2>
	<p class="mb-5 mt-1 max-w-xl text-sm text-muted">
		Give your agent accounts it may use, like GitHub or a hosting dashboard. Each login is encrypted on this device and only your server can unlock it. The agent refers to them by label and never prints them. Don’t paste passwords into chat.
	</p>
	<SecretList kind="env" empty="No logins yet. Add one below." />
</section>

<section class="mt-12">
	<h2 class="mb-5 text-label">Add a login</h2>
	<EnvForm />
</section>
