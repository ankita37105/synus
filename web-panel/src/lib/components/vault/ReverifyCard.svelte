<script lang="ts">
	// 423 vault_locked: Synus locked the vault because something about an unlock attempt looked wrong.
	import { vault } from '$lib/vault/vault.svelte';
	import Icon from '../Icon.svelte';
	import ProofForm from './ProofForm.svelte';
</script>

<div class="max-w-xl rounded-xl border border-border-strong px-6 py-8" data-testid="vault-reverify" role="alert">
	<Icon name="shield" size={26} class="mb-3" />
	<h3 class="text-lg font-medium">Vault locked for your safety</h3>
	<p class="mt-1.5 text-sm text-muted">
		An attempt to open your vault looked wrong (for example from another device, or a repeated request), so Synus locked it and signed out your other sessions. Nothing was exposed: your data is encrypted and only you can open it.
	</p>
	<p class="mb-5 mt-2 text-sm text-muted">Confirm it is you to continue.</p>
	<ProofForm purpose="reverify" onverified={() => void vault.refresh()} />
</div>
