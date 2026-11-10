<script lang="ts">
  import type { Snippet } from 'svelte';
  import { slide } from 'svelte/transition';
  import Spinner from './Spinner.svelte';
  import Badge from './Badge.svelte';

  // SubAgentCard — states: running, done, error. Collapsible detail panel that
  // mirrors a sub-agent DAG node's live progress (subagent_delta sync events).
  interface Props {
    name: string;
    status?: 'running' | 'done' | 'error';
    model?: string;
    summary?: string;
    expanded?: boolean;
    children?: Snippet; // detail body (streamed output, tool calls, etc.)
  }
  let {
    name,
    status = 'running',
    model,
    summary = '',
    expanded = $bindable(false),
    children
  }: Props = $props();

  const toneByStatus = { running: 'accent', done: 'ok', error: 'err' } as const;
  const labelByStatus = { running: 'Running', done: 'Done', error: 'Error' } as const;
  const bodyId = `sac-${Math.random().toString(36).slice(2, 9)}`;
</script>

<section class="card card--{status}">
  <button
    class="card__head"
    type="button"
    aria-expanded={expanded}
    aria-controls={bodyId}
    onclick={() => (expanded = !expanded)}
  >
    <span class="card__status" aria-hidden="true">
      {#if status === 'running'}
        <Spinner size="sm" />
      {:else if status === 'done'}
        <span class="card__glyph card__glyph--ok">✓</span>
      {:else}
        <span class="card__glyph card__glyph--err">!</span>
      {/if}
    </span>

    <span class="card__meta">
      <span class="card__name">{name}</span>
      {#if summary}<span class="card__summary">{summary}</span>{/if}
    </span>

    {#if model}
      <Badge variant="model">{model}</Badge>
    {/if}
    <Badge variant="status" tone={toneByStatus[status]}>{labelByStatus[status]}</Badge>

    <span class="card__chevron" class:card__chevron--open={expanded} aria-hidden="true">▾</span>
  </button>

  {#if expanded}
    <div class="card__body" id={bodyId} transition:slide={{ duration: 160 }}>
      {@render children?.()}
    </div>
  {/if}
</section>

<style>
  .card {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    background: var(--bg-elev);
    overflow: hidden;
  }
  .card--running {
    border-left: 3px solid var(--accent);
  }
  .card--done {
    border-left: 3px solid var(--ok);
  }
  .card--error {
    border-left: 3px solid var(--err);
  }

  .card__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    width: 100%;
    padding: var(--sp-3);
    background: none;
    border: none;
    color: var(--text);
    font-family: var(--font);
    text-align: left;
    cursor: pointer;
  }
  .card__head:hover {
    background: var(--bg-input);
  }

  .card__status {
    flex: none;
    width: 22px;
    display: inline-flex;
    justify-content: center;
  }
  .card__glyph {
    width: 18px;
    height: 18px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--r-full);
    font-size: var(--fs-xs);
    font-weight: 700;
    color: #ffffff;
  }
  .card__glyph--ok {
    background: var(--ok);
  }
  .card__glyph--err {
    background: var(--err);
  }

  .card__meta {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 1px;
  }
  .card__name {
    font-size: var(--fs-sm);
    font-weight: 600;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .card__summary {
    font-size: var(--fs-xs);
    color: var(--text-dim);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .card__chevron {
    flex: none;
    color: var(--text-dim);
    transition: transform var(--d-fast) var(--ease);
  }
  .card__chevron--open {
    transform: rotate(180deg);
  }

  .card__body {
    padding: var(--sp-3);
    border-top: 1px solid var(--border);
    font-size: var(--fs-sm);
    line-height: var(--lh);
  }
  @media (prefers-reduced-motion: reduce) {
    .card__chevron {
      transition: none;
    }
  }
</style>
