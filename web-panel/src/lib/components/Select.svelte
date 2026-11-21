<script lang="ts">
	import Icon from './Icon.svelte';

	interface Props {
		label?: string;
		hint?: string;
		value?: string;
		options: { value: string; label: string }[];
		class?: string;
		onchange?: (v: string) => void;
	}
	let { label, hint, value = $bindable(''), options, class: cls = '', onchange }: Props = $props();
	const fid = `s${Math.random().toString(36).slice(2, 9)}`;
	const descId = `${fid}-desc`;
</script>

<div class="flex flex-col gap-1.5 {cls}">
	{#if label}<label for={fid} class="label">{label}</label>{/if}
	<div class="relative">
		<select
			id={fid}
			bind:value
			onchange={() => onchange?.(value)}
			aria-describedby={hint ? descId : undefined}
			class="pressable h-10 w-full appearance-none rounded-ctl border border-[var(--input-border)] bg-bg pl-3 pr-9 text-base text-fg hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft"
		>
			{#each options as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
		</select>
		<Icon
			name="chevron-down"
			size={16}
			class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-subtle"
		/>
	</div>
	{#if hint}<p class="text-sm text-subtle" id={descId}>{hint}</p>{/if}
</div>
