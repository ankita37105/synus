<script lang="ts">
  import type { Snippet } from 'svelte';

  // Badge — variants: credit, model, status.
  // `status` tone colours the status variant (ok/warn/err/neutral).
  interface Props {
    variant?: 'credit' | 'model' | 'status';
    tone?: 'neutral' | 'ok' | 'warn' | 'err' | 'accent';
    children?: Snippet;
  }
  let { variant = 'status', tone = 'neutral', children }: Props = $props();
</script>

<span class="badge badge--{variant} badge--{tone}">
  {#if variant === 'status'}
    <span class="badge__dot" aria-hidden="true"></span>
  {/if}
  {@render children?.()}
</span>

<style>
  .badge {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    padding: 2px var(--sp-2);
    border-radius: var(--r-full);
    font-size: var(--fs-xs);
    font-weight: 600;
    line-height: var(--lh-tight);
    white-space: nowrap;
    background: var(--bg-input);
    color: var(--text-dim);
  }

  .badge--credit {
    background: color-mix(in srgb, var(--ok) 18%, transparent);
    color: var(--ok);
  }
  .badge--model {
    background: color-mix(in srgb, var(--accent) 16%, transparent);
    color: var(--accent);
    font-weight: 500;
    font-family: var(--font);
  }

  .badge__dot {
    width: 6px;
    height: 6px;
    border-radius: var(--r-full);
    background: currentColor;
    flex: none;
  }

  /* tones (primarily for the status variant) */
  .badge--accent {
    color: var(--accent);
  }
  .badge--ok {
    color: var(--ok);
  }
  .badge--warn {
    color: var(--warn);
  }
  .badge--err {
    color: var(--err);
  }
</style>
