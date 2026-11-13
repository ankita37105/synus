<script lang="ts">
	import { passphraseStrength } from '$lib/vault/util';
	interface Props {
		value: string;
	}
	let { value }: Props = $props();
	const s = $derived(passphraseStrength(value));
</script>

<div class="space-y-1.5" data-testid="strength">
	<div class="flex gap-1" aria-hidden="true">
		{#each [1, 2, 3, 4] as n (n)}
			<span class="h-1 flex-1 rounded-full {s.score >= n && value ? 'bg-fg' : 'bg-border'}"></span>
		{/each}
	</div>
	<p class="text-sm {s.tooShort && value ? 'text-danger' : 'text-subtle'}" aria-live="polite">{s.label}</p>
</div>
