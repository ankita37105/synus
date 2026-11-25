<script lang="ts">
	// On/off switch primitive. Use this; agent/Switch.svelte is a thin alias kept for old imports.
	interface Props {
		checked: boolean;
		label: string;
		disabled?: boolean;
		onchange: (next: boolean) => void;
	}
	let { checked, label, disabled = false, onchange }: Props = $props();
</script>

<button
	type="button"
	role="switch"
	aria-checked={checked}
	aria-label={label}
	{disabled}
	class="pressable relative h-6 w-10 shrink-0 coarse:before:absolute coarse:before:-inset-x-1 coarse:before:-inset-y-3 coarse:before:content-[''] rounded-full border border-border-strong disabled:opacity-50 {checked ? 'bg-inverse' : 'bg-raised'}"
	onclick={() => onchange(!checked)}
>
	<span class="absolute top-[3px] h-4 w-4 rounded-full transition-all duration-150 {checked ? 'left-[19px] bg-on-inverse' : 'left-[3px] bg-subtle'}"></span>
</button>
