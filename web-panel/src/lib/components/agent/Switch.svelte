<script lang="ts">
	// Kept for old imports: the primitive lives at $lib/components/Switch.svelte.
	import Switch from '../Switch.svelte';
	interface Props {
		checked: boolean;
		label: string;
		disabled?: boolean;
		onchange: (next: boolean) => void;
	}
	let { checked, label, disabled = false, onchange }: Props = $props();
</script>

<Switch {checked} {label} {disabled} {onchange} />
