<script lang="ts">
	import type { Snippet } from 'svelte';
	import Spinner from './Spinner.svelte';

	interface Props {
		variant?: 'primary' | 'accent' | 'secondary' | 'ghost' | 'danger';
		size?: 'sm' | 'md' | 'lg';
		/** square/round icon-only button */
		icon?: boolean;
		round?: boolean;
		loading?: boolean;
		disabled?: boolean;
		type?: 'button' | 'submit';
		href?: string;
		class?: string;
		label?: string;
		onclick?: (e: MouseEvent) => void;
		children?: Snippet;
	}
	let {
		variant = 'secondary',
		size = 'md',
		icon = false,
		round = false,
		loading = false,
		disabled = false,
		type = 'button',
		href,
		class: cls = '',
		label,
		onclick,
		children
	}: Props = $props();

	const variants = {
		// quiet by default: hairline edges, fills only on hover; the accent is for the rare main action
		primary: 'bg-inverse text-on-inverse hover:opacity-90 border border-transparent',
		accent: 'bg-accent text-on-accent hover:bg-accent-hover border border-transparent',
		secondary: 'bg-transparent text-fg border border-border-strong hover:bg-hover hover:border-input-border',
		ghost: 'bg-transparent text-muted hover:text-fg hover:bg-hover border border-transparent',
		danger: 'bg-transparent text-danger border border-border-strong hover:bg-danger-soft hover:border-transparent'
	};
	const sizes = {
		sm: 'h-8 coarse:h-11 text-sm gap-1.5',
		md: 'h-10 coarse:h-11 text-label gap-2',
		lg: 'h-12 text-base gap-2'
	};
	const pad = { sm: 'px-3.5', md: 'px-4', lg: 'px-6' };
	const sq = { sm: 'w-8 coarse:w-11', md: 'w-10 coarse:w-11', lg: 'w-12' };

	const classes = $derived(
		`pressable inline-flex select-none items-center justify-center whitespace-nowrap font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-bg disabled:cursor-not-allowed disabled:opacity-40 rounded-full ${variants[variant]} ${sizes[size]} ${icon ? sq[size] : pad[size]} ${cls}`
	);
</script>

{#if href && !disabled}
	<a {href} class={classes} aria-label={label}>{@render children?.()}</a>
{:else}
	<button {type} class={classes} disabled={disabled || loading} aria-label={label} {onclick}>
		{#if loading}<Spinner size={14} />{/if}
		{@render children?.()}
	</button>
{/if}
