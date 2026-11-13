<script lang="ts">
	import Icon from '../Icon.svelte';
</script>

<p class="flex max-w-xl items-start gap-2.5 rounded-md border border-border px-4 py-3 text-sm text-muted" data-testid="honest-copy">
	<Icon name="lock" size={15} class="mt-[3px] text-subtle" />
	<span>
		Only you can open this vault. Synus stores it encrypted and cannot read it. If you lose your passphrase, recovery code, all trusted devices and passkeys, and have no recovery server, the data cannot be recovered.
	</span>
</p>
