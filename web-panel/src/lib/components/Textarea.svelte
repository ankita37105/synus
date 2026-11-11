<script lang="ts">
	interface Props {
		label?: string;
		hint?: string;
		error?: string;
		value?: string;
		rows?: number;
		placeholder?: string;
		mono?: boolean;
		spellcheck?: boolean;
		class?: string;
	}
	let {
		label,
		hint,
		error,
		value = $bindable(''),
		rows = 4,
		placeholder,
		mono = false,
		spellcheck = false,
		class: cls = ''
	}: Props = $props();
	const fid = `t${Math.random().toString(36).slice(2, 9)}`;
</script>

<div class="flex flex-col gap-1.5 {cls}">
	{#if label}<label for={fid} class="label">{label}</label>{/if}
	<textarea
		id={fid}
		{rows}
		{placeholder}
		{spellcheck}
		autocomplete="off"
		bind:value
		class="pressable w-full resize-y rounded-md border bg-transparent px-3 py-2.5 text-base text-fg placeholder:text-subtle hover:border-border-strong focus:border-accent focus:outline-none {error
			? 'border-danger'
			: 'border-border'} {mono ? 'font-mono text-sm' : ''}"
	></textarea>
	{#if error}
		<p class="text-sm text-danger">{error}</p>
	{:else if hint}
		<p class="text-sm text-subtle">{hint}</p>
	{/if}
</div>
