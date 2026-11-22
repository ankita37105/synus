<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { HTMLInputAttributes } from 'svelte/elements';

	interface Props {
		label?: string;
		hint?: string;
		error?: string;
		value?: string;
		type?: string;
		name?: string;
		placeholder?: string;
		autocomplete?: HTMLInputAttributes['autocomplete'];
		required?: boolean;
		disabled?: boolean;
		mono?: boolean;
		class?: string;
		id?: string;
		oninput?: (e: Event) => void;
		trailing?: Snippet;
	}
	let {
		label,
		hint,
		error,
		value = $bindable(''),
		type = 'text',
		name,
		placeholder,
		autocomplete,
		required = false,
		disabled = false,
		mono = false,
		class: cls = '',
		id,
		oninput,
		trailing
	}: Props = $props();

	const uid = `f${Math.random().toString(36).slice(2, 9)}`;
	const fid = $derived(id ?? uid);
	const descId = $derived(`${fid}-desc`);
</script>

<div class="flex flex-col gap-1.5 {cls}">
	{#if label}<label for={fid} class="label">{label}</label>{/if}
	<div class="relative">
		<input
			id={fid}
			{name}
			{type}
			{placeholder}
			{autocomplete}
			{required}
			{disabled}
			bind:value
			{oninput}
			aria-invalid={error ? 'true' : undefined}
			aria-describedby={error || hint ? descId : undefined}
			class="pressable h-10 w-full rounded-ctl border bg-transparent px-3 text-[16px] text-fg md:text-base placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft disabled:opacity-50 {error
				? 'border-danger'
				: 'border-[var(--input-border)]'} {mono ? 'font-mono text-sm' : ''} {trailing ? 'pr-11' : ''}"
		/>
		{#if trailing}<div class="absolute inset-y-0 right-1 flex items-center">{@render trailing()}</div>{/if}
	</div>
	{#if error}
		<p class="text-sm text-danger" id={descId}>{error}</p>
	{:else if hint}
		<p class="text-sm text-subtle" id={descId}>{hint}</p>
	{/if}
</div>
