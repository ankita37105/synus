<script lang="ts">
	import ProviderList from '../../models/ProviderList.svelte';
	import DefaultModel from '../../models/DefaultModel.svelte';
	import LoadBalancing from '../../models/LoadBalancing.svelte';
	import ModelKeyForm from '../../ModelKeyForm.svelte';
</script>

<section>
	<h3 class="text-label">Providers</h3>
	<p class="mb-5 mt-1 max-w-xl text-sm text-muted">
		Bring your own key from any provider. You can use it on Synus right away, with no server, or lock it to your own server so only that server can unlock it. Synus itself is free.
	</p>
	<ProviderList empty="No model keys yet. Add one below to start chatting." />
</section>

<section class="mt-12">
	<h3 class="mb-5 text-label">Add provider key</h3>
	<ModelKeyForm />
</section>

<section class="mt-12 max-w-xl">
	<h3 class="mb-3 text-label">Default model</h3>
	<DefaultModel />
</section>

<LoadBalancing />
