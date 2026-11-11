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
			class="pressable h-10 w-full rounded-md border bg-transparent px-3 text-base text-fg placeholder:text-subtle hover:border-border-strong focus:border-accent focus:outline-none disabled:opacity-50 {error
				? 'border-danger'
				: 'border-border'} {mono ? 'font-mono text-sm' : ''} {trailing ? 'pr-11' : ''}"
		/>
		{#if trailing}<div class="absolute inset-y-0 right-1 flex items-center">{@render trailing()}</div>{/if}
	</div>
	{#if error}
		<p class="text-sm text-danger">{error}</p>
	{:else if hint}
		<p class="text-sm text-subtle">{hint}</p>
	{/if}
</div>
