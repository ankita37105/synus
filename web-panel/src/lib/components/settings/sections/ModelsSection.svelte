<script lang="ts">
	import ProviderList from '../../models/ProviderList.svelte';
	import DefaultModel from '../../models/DefaultModel.svelte';
	import LoadBalancing from '../../models/LoadBalancing.svelte';
	import ModelKeyForm from '../../ModelKeyForm.svelte';
	import SettingsSection from '../SettingsSection.svelte';
</script>

<SettingsSection
	id="models-providers"
	title="Providers"
	description="Bring a key from any provider. Use it right away, or lock it to one of your servers so only that server can read it."
>
	<ProviderList empty="No model keys yet. Add one below to start chatting." />
</SettingsSection>

<SettingsSection id="models-add" title="Add provider key" description="Paste a key and pick where it can be used.">
	<ModelKeyForm />
</SettingsSection>

<SettingsSection id="models-default" title="Default model" description="Applies to new chats.">
	<div class="max-w-xl"><DefaultModel /></div>
</SettingsSection>

<LoadBalancing />
