<script lang="ts">
	// Person avatar: neutral monochrome initials (the agent has its own coloured avatar).
	interface Props {
		name?: string;
		size?: number;
	}
	let { name = '', size = 28 }: Props = $props();
	const initials = $derived(
		name
			.trim()
			.split(/\s+/)
			.slice(0, 2)
			.map((w) => w[0]?.toUpperCase() ?? '')
			.join('') || '?'
	);
</script>

<span
	class="inline-flex shrink-0 select-none items-center justify-center rounded-full border border-border-strong bg-raised font-medium text-fg"
	style="width:{size}px;height:{size}px;font-size:{Math.round(size * 0.4)}px"
	aria-hidden="true">{initials}</span
>
