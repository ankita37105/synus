<script lang="ts">
	import type { Snippet } from 'svelte';
	interface Props {
		tone?: 'neutral' | 'accent' | 'ok' | 'warn' | 'err';
		children?: Snippet;
	}
	let { tone = 'neutral', children }: Props = $props();
	const tones = {
		// pill chips: soft fill, no loud outline
		neutral: 'text-muted bg-raised',
		accent: 'text-accent-hover bg-accent-soft',
		ok: 'text-done bg-done-soft',
		warn: 'text-waiting bg-waiting-soft',
		err: 'text-danger bg-danger-soft'
	};
</script>

<span
	class="inline-flex h-5 items-center gap-1 whitespace-nowrap rounded-full border border-transparent px-2 text-xs font-medium {tones[tone]}"
>
	{@render children?.()}
</span>
