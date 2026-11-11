<script lang="ts">
	import type { Snippet } from 'svelte';
	interface Props {
		tone?: 'neutral' | 'accent' | 'ok' | 'warn' | 'err';
		children?: Snippet;
	}
	let { tone = 'neutral', children }: Props = $props();
	const tones = {
		neutral: 'text-muted border-border',
		accent: 'text-accent border-accent',
		ok: 'text-done border-border',
		warn: 'text-waiting border-border',
		err: 'text-danger border-border'
	};
</script>

<span
	class="inline-flex items-center gap-1 rounded-full border px-2 py-px text-xs font-medium {tones[tone]}"
>
	{@render children?.()}
</span>
