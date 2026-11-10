<script lang="ts">
  import type { Snippet } from 'svelte';
  import Spinner from './Spinner.svelte';

  // MessageBubble — variants: incoming, outgoing, system.
  // States: sending, sent, failed. Streaming deltas should set `live` so
  // assistive tech announces incremental text politely.
  interface Props {
    variant?: 'incoming' | 'outgoing' | 'system';
    status?: 'sending' | 'sent' | 'failed';
    author?: string;
    timestamp?: Date | number | string;
    live?: boolean;
    onretry?: () => void;
    children?: Snippet;
  }
  let {
    variant = 'incoming',
    status = 'sent',
    author,
    timestamp,
    live = false,
    onretry,
    children
  }: Props = $props();

  const time = $derived.by(() => {
    if (timestamp == null) return '';
    const d = timestamp instanceof Date ? timestamp : new Date(timestamp);
    if (Number.isNaN(d.getTime())) return '';
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  });
</script>

{#if variant === 'system'}
  <div class="row row--system">
    <div class="system" role="note">{@render children?.()}</div>
  </div>
{:else}
  <div class="row row--{variant}">
    <div
      class="bubble bubble--{variant}"
      class:bubble--failed={status === 'failed'}
      aria-live={live ? 'polite' : undefined}
    >
      {#if author && variant === 'incoming'}
        <span class="bubble__author">{author}</span>
      {/if}
      <div class="bubble__body">{@render children?.()}</div>
      <div class="bubble__meta">
        {#if time}<time class="bubble__time">{time}</time>{/if}
        {#if variant === 'outgoing'}
          {#if status === 'sending'}
            <Spinner size="sm" label="Sending" />
          {:else if status === 'sent'}
            <span class="bubble__check" aria-label="Sent" title="Sent">✓</span>
          {:else if status === 'failed'}
            <button class="bubble__retry" type="button" onclick={() => onretry?.()}>
              Failed · Retry
            </button>
          {/if}
        {/if}
      </div>
    </div>
  </div>
{/if}

<style>
  .row {
    display: flex;
    padding: 2px var(--sp-2);
  }
  .row--incoming {
    justify-content: flex-start;
  }
  .row--outgoing {
    justify-content: flex-end;
  }
  .row--system {
    justify-content: center;
    padding: var(--sp-2);
  }

  .bubble {
    max-width: min(76ch, 86%);
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--r-lg);
    font-size: var(--fs-md);
    line-height: var(--lh);
    box-shadow: var(--sh-1);
    word-break: break-word;
    overflow-wrap: anywhere;
  }
  .bubble--incoming {
    background: var(--bg-input);
    color: var(--text);
    border-bottom-left-radius: var(--r-sm);
  }
  .bubble--outgoing {
    background: var(--accent);
    color: #ffffff;
    border-bottom-right-radius: var(--r-sm);
  }
  .bubble--failed {
    opacity: 0.85;
    outline: 1px solid var(--err);
  }

  .bubble__author {
    display: block;
    font-size: var(--fs-xs);
    font-weight: 600;
    color: var(--accent);
    margin-bottom: 2px;
  }
  .bubble__body :global(p) {
    margin: 0 0 var(--sp-2);
  }
  .bubble__body :global(p:last-child) {
    margin-bottom: 0;
  }
  .bubble__body :global(pre) {
    margin: var(--sp-2) 0;
    padding: var(--sp-2);
    background: rgba(0, 0, 0, 0.28);
    border-radius: var(--r-sm);
    overflow-x: auto;
    font-size: var(--fs-sm);
  }

  .bubble__meta {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: var(--sp-2);
    margin-top: 2px;
    font-size: var(--fs-xs);
  }
  .bubble__time {
    color: var(--text-dim);
  }
  .bubble--outgoing .bubble__time,
  .bubble--outgoing .bubble__check {
    color: rgba(255, 255, 255, 0.72);
  }
  .bubble__check {
    font-weight: 700;
  }
  .bubble__retry {
    background: none;
    border: none;
    padding: 0;
    color: var(--err);
    font: inherit;
    font-size: var(--fs-xs);
    font-weight: 600;
    cursor: pointer;
    text-decoration: underline;
  }

  .system {
    max-width: 80%;
    padding: var(--sp-1) var(--sp-3);
    background: var(--bg-elev);
    color: var(--text-dim);
    border-radius: var(--r-full);
    font-size: var(--fs-sm);
    text-align: center;
  }
</style>
