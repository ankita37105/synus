<script lang="ts">
  import type { Snippet } from 'svelte';
  import Spinner from './Spinner.svelte';

  // Button — variants: primary, secondary, ghost, danger.
  // States: default, hover, active, disabled, loading.
  // Renders a <button> or an <a> when `href` is set.
  interface Props {
    variant?: 'primary' | 'secondary' | 'ghost' | 'danger';
    type?: 'button' | 'submit' | 'reset';
    disabled?: boolean;
    loading?: boolean;
    href?: string;
    block?: boolean;
    title?: string;
    ariaLabel?: string;
    onclick?: (e: MouseEvent) => void;
    children?: Snippet;
  }
  let {
    variant = 'primary',
    type = 'button',
    disabled = false,
    loading = false,
    href,
    block = false,
    title,
    ariaLabel,
    onclick,
    children
  }: Props = $props();

  const isDisabled = $derived(disabled || loading);

  function handleClick(e: MouseEvent) {
    if (isDisabled) {
      e.preventDefault();
      return;
    }
    onclick?.(e);
  }
</script>

{#if href}
  <a
    class="btn btn--{variant}"
    class:btn--block={block}
    class:btn--loading={loading}
    href={isDisabled ? undefined : href}
    role="button"
    aria-disabled={isDisabled}
    aria-busy={loading}
    aria-label={ariaLabel}
    {title}
    tabindex={isDisabled ? -1 : 0}
    onclick={handleClick}
  >
    {#if loading}<Spinner size="sm" />{/if}
    <span class="btn__label">{@render children?.()}</span>
  </a>
{:else}
  <button
    class="btn btn--{variant}"
    class:btn--block={block}
    class:btn--loading={loading}
    {type}
    disabled={isDisabled}
    aria-busy={loading}
    aria-label={ariaLabel}
    {title}
    onclick={handleClick}
  >
    {#if loading}<Spinner size="sm" />{/if}
    <span class="btn__label">{@render children?.()}</span>
  </button>
{/if}

<style>
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    min-height: 40px;
    padding: 0 var(--sp-4);
    border: 1px solid transparent;
    border-radius: var(--r-md);
    font-family: var(--font);
    font-size: var(--fs-sm);
    font-weight: 600;
    line-height: var(--lh-tight);
    text-decoration: none;
    cursor: pointer;
    user-select: none;
    transition:
      background var(--d-fast) var(--ease),
      border-color var(--d-fast) var(--ease),
      transform var(--d-fast) var(--ease),
      opacity var(--d-fast) var(--ease);
  }
  .btn:active {
    transform: translateY(1px);
  }
  .btn--block {
    display: flex;
    width: 100%;
  }
  .btn[disabled],
  .btn[aria-disabled='true'] {
    opacity: 0.5;
    cursor: not-allowed;
    pointer-events: none;
  }
  .btn--loading {
    cursor: progress;
  }

  .btn--primary {
    background: var(--accent);
    color: #ffffff;
  }
  .btn--primary:hover {
    background: var(--accent-hover);
  }

  .btn--secondary {
    background: var(--bg-input);
    color: var(--text);
    border-color: var(--border);
  }
  .btn--secondary:hover {
    background: var(--bg-elev);
  }

  .btn--ghost {
    background: transparent;
    color: var(--accent);
  }
  .btn--ghost:hover {
    background: color-mix(in srgb, var(--accent) 14%, transparent);
  }

  .btn--danger {
    background: var(--err);
    color: #ffffff;
  }
  .btn--danger:hover {
    background: color-mix(in srgb, var(--err) 85%, #ffffff);
  }

  @media (prefers-reduced-motion: reduce) {
    .btn {
      transition: none;
    }
    .btn:active {
      transform: none;
    }
  }
</style>
