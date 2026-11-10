<script lang="ts">
  import type { Snippet } from 'svelte';
  import { fade, scale } from 'svelte/transition';

  // Modal — states: open, closing (transitions). role=dialog, aria-modal.
  // Traps focus, closes on Escape and backdrop click, restores focus on close.
  interface Props {
    open?: boolean;
    title?: string;
    closeOnBackdrop?: boolean;
    closeOnEscape?: boolean;
    onclose?: () => void;
    header?: Snippet;
    children?: Snippet;
    footer?: Snippet;
  }
  let {
    open = $bindable(false),
    title,
    closeOnBackdrop = true,
    closeOnEscape = true,
    onclose,
    header,
    children,
    footer
  }: Props = $props();

  const titleId = `modal-title-${Math.random().toString(36).slice(2, 9)}`;
  let dialogEl = $state<HTMLDivElement | null>(null);
  let restoreTo: HTMLElement | null = null;

  function close() {
    open = false;
    onclose?.();
  }

  function onKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape' && closeOnEscape) {
      e.stopPropagation();
      close();
      return;
    }
    if (e.key !== 'Tab' || !dialogEl) return;
    const focusable = dialogEl.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), textarea, input, select, [tabindex]:not([tabindex="-1"])'
    );
    if (focusable.length === 0) {
      e.preventDefault();
      return;
    }
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    const activeEl = document.activeElement as HTMLElement | null;
    if (e.shiftKey && activeEl === first) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && activeEl === last) {
      e.preventDefault();
      first.focus();
    }
  }

  // Manage focus + background scroll lock while open.
  $effect(() => {
    if (!open) return;
    restoreTo = document.activeElement as HTMLElement | null;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    // Focus the first focusable element (or the dialog itself) after mount.
    queueMicrotask(() => {
      const target =
        dialogEl?.querySelector<HTMLElement>(
          'a[href], button:not([disabled]), textarea, input, select, [tabindex]:not([tabindex="-1"])'
        ) ?? dialogEl;
      target?.focus();
    });

    return () => {
      document.body.style.overflow = prevOverflow;
      restoreTo?.focus?.();
    };
  });
</script>

{#if open}
  <!-- Backdrop is a presentational click target; keyboard users close via Escape (handled on the dialog). -->
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <div
    class="backdrop"
    role="presentation"
    transition:fade={{ duration: 160 }}
    onclick={(e) => {
      if (closeOnBackdrop && e.target === e.currentTarget) close();
    }}
  >
    <div
      class="modal"
      bind:this={dialogEl}
      role="dialog"
      aria-modal="true"
      aria-labelledby={title ? titleId : undefined}
      tabindex="-1"
      transition:scale={{ duration: 180, start: 0.96 }}
      onkeydown={onKeydown}
    >
      <div class="modal__head">
        {#if header}
          {@render header()}
        {:else if title}
          <h2 class="modal__title" id={titleId}>{title}</h2>
        {/if}
        <button class="modal__close" type="button" aria-label="Close" onclick={close}>✕</button>
      </div>
      <div class="modal__body">
        {@render children?.()}
      </div>
      {#if footer}
        <div class="modal__foot">
          {@render footer()}
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 1000;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: var(--sp-4);
    background: rgba(0, 0, 0, 0.55);
  }
  .modal {
    width: 100%;
    max-width: 480px;
    max-height: calc(100dvh - var(--sp-8));
    display: flex;
    flex-direction: column;
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
    box-shadow: var(--sh-2);
    overflow: hidden;
  }
  .modal:focus {
    outline: none;
  }
  .modal__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-4);
    border-bottom: 1px solid var(--border);
  }
  .modal__title {
    flex: 1;
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
  }
  .modal__close {
    flex: none;
    background: none;
    border: none;
    padding: var(--sp-1);
    color: var(--text-dim);
    font-size: var(--fs-md);
    line-height: 1;
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .modal__close:hover {
    color: var(--text);
    background: var(--bg-input);
  }
  .modal__body {
    padding: var(--sp-4);
    overflow-y: auto;
  }
  .modal__foot {
    display: flex;
    justify-content: flex-end;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-4);
    border-top: 1px solid var(--border);
  }
</style>
