<script lang="ts">
	interface Props {
		state: 'running' | 'waiting' | 'done' | 'error' | 'idle';
		pulse?: boolean;
		size?: number;
		/** screen-reader text: colour alone must not carry the status */
		label?: string;
	}
	let { state, pulse = state === 'running', size = 8, label }: Props = $props();
	const colors = {
		running: 'var(--st-running)',
		waiting: 'var(--st-waiting)',
		done: 'var(--st-done)',
		error: 'var(--st-error)',
		idle: 'var(--subtle)'
	};
	// soft ring around a pulsing dot so it reads at small sizes
	const halos = {
		running: 'var(--st-running-soft)',
		waiting: 'var(--st-waiting-soft)',
		done: 'var(--st-done-soft)',
		error: 'var(--st-error-soft)',
		idle: 'transparent'
	};
</script>

<span
	class="inline-block shrink-0 rounded-full"
	style="width:{size}px;height:{size}px;background:{colors[state]};{pulse
		? `box-shadow:0 0 0 3px ${halos[state]};animation: pulse-dot 1.6s ease-in-out infinite`
		: ''}"
	aria-hidden="true"
></span>{#if label}<span class="sr-only">{label}</span>{/if}
