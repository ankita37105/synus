<script lang="ts">
	import { monogram, safeIconUrl } from '$lib/util/connectors';

	interface Props {
		name: string;
		iconUrl?: string | undefined;
		size?: number;
	}
	let { name, iconUrl, size = 36 }: Props = $props();
	let failed = $state(false);
	const url = $derived(safeIconUrl(iconUrl));
</script>

<span
	class="flex shrink-0 items-center justify-center overflow-hidden rounded-lg border border-border bg-raised text-muted"
	style="width:{size}px;height:{size}px"
	aria-hidden="true"
	data-testid="connector-icon"
>
	{#if url && !failed}
		<img src={url} alt="" loading="lazy" referrerpolicy="no-referrer" class="h-full w-full object-contain p-1.5" onerror={() => (failed = true)} />
	{:else}
		<span class="text-xs font-semibold tracking-normal">{monogram(name)}</span>
	{/if}
</span>
