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
	const descId = `${fid}-desc`;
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
		aria-invalid={error ? 'true' : undefined}
		aria-describedby={error || hint ? descId : undefined}
		class="pressable w-full resize-y rounded-ctl border bg-transparent px-3 py-2.5 text-base text-fg placeholder:text-subtle hover:border-[var(--input-border-hover)] focus:border-accent focus:outline-none focus-visible:ring-[3px] focus-visible:ring-accent-soft {error
			? 'border-danger'
			: 'border-[var(--input-border)]'} {mono ? 'font-mono text-sm' : ''}"
	></textarea>
	{#if error}
		<p class="text-sm text-danger" id={descId}>{error}</p>
	{:else if hint}
		<p class="text-sm text-subtle" id={descId}>{hint}</p>
	{/if}
</div>
