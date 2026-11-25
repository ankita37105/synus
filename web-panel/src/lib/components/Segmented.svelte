<script lang="ts" generics="T extends string">
	// Pill tabs / segmented control (activity filters, auth-type toggle, rule modes).
	interface Props {
		options: { value: T; label: string; count?: number }[];
		value: T;
		onchange?: (v: T) => void;
		label?: string;
		size?: 'sm' | 'md';
	}
	let { options, value = $bindable(), onchange, label, size = 'md' }: Props = $props();
</script>

<div
	role="group"
	aria-label={label}
	class="inline-flex max-w-full gap-0.5 overflow-x-auto rounded-full border border-border bg-transparent p-0.5"
>
	{#each options as o (o.value)}
		<button
			type="button"
			aria-pressed={value === o.value}
			class="pressable inline-flex coarse:min-w-11 items-center justify-center gap-1.5 whitespace-nowrap rounded-full px-3.5 {size === 'sm'
				? 'h-7 coarse:h-11 text-sm'
				: 'h-8 coarse:h-11 text-label'} {value === o.value
				? 'bg-raised text-fg'
				: 'text-muted hover:text-fg'}"
			onclick={() => {
				value = o.value;
				onchange?.(o.value);
			}}
		>
			{o.label}
			{#if o.count}<span class="text-xs text-subtle">{o.count}</span>{/if}
		</button>
	{/each}
</div>
