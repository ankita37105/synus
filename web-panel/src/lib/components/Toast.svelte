<script lang="ts">
  import type { Snippet } from 'svelte';
  import { fly } from 'svelte/transition';

  // Toast — variants: info, ok, warn, err. States: enter, visible, exit
  // (enter/exit handled by Svelte transitions). Auto-dismisses after `duration`
  // ms unless duration <= 0. role=status so screen readers announce it.
  interface Props {
    variant?: 'info' | 'ok' | 'warn' | 'err';
    duration?: number;
    dismissible?: boolean;
    onclose?: () => void;
    children?: Snippet;
  }
  let {
    variant = 'info',
    duration = 4000,
    dismissible = true,
    onclose,
    children
  }: Props = $props();

  const icons = { info: 'ℹ', ok: '✓', warn: '!', err: '✕' } as const;

  $effect(() => {
    if (duration <= 0) return;
    const t = setTimeout(() => onclose?.(), duration);
    return () => clearTimeout(t);
  });
</script>

<div
  class="toast toast--{variant}"
  role="status"
  aria-live={variant === 'err' ? 'assertive' : 'polite'}
  transition:fly={{ y: 16, duration: 200 }}
>
  <span class="toast__icon" aria-hidden="true">{icons[variant]}</span>
  <span class="toast__msg">{@render children?.()}</span>
  {#if dismissible}
    <button class="toast__close" type="button" aria-label="Dismiss" onclick={() => onclose?.()}>
      ✕
    </button>
  {/if}
</div>

<style>
  .toast {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-width: 240px;
    max-width: 420px;
    padding: var(--sp-3) var(--sp-4);
    background: var(--bg-elev);
    color: var(--text);
    border-left: 3px solid var(--accent);
    border-radius: var(--r-md);
    box-shadow: var(--sh-2);
    font-size: var(--fs-sm);
  }
  .toast--ok {
    border-left-color: var(--ok);
  }
  .toast--warn {
    border-left-color: var(--warn);
  }
  .toast--err {
    border-left-color: var(--err);
  }

  .toast__icon {
    flex: none;
    width: 22px;
    height: 22px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--r-full);
    font-size: var(--fs-xs);
    font-weight: 700;
    color: #ffffff;
    background: var(--accent);
  }
  .toast--ok .toast__icon {
    background: var(--ok);
  }
  .toast--warn .toast__icon {
    background: var(--warn);
  }
  .toast--err .toast__icon {
    background: var(--err);
  }

  .toast__msg {
    flex: 1;
    min-width: 0;
    line-height: var(--lh);
  }
  .toast__close {
    flex: none;
    background: none;
    border: none;
    padding: var(--sp-1);
    color: var(--text-dim);
    font-size: var(--fs-sm);
    line-height: 1;
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .toast__close:hover {
    color: var(--text);
    background: var(--bg-input);
  }
</style>
