<script lang="ts">
  import { goto } from '$app/navigation';
  import Button from '$lib/components/Button.svelte';
  import { createThread } from './threads';

  // Index view: no thread selected. On desktop this is the empty state beside
  // the thread list; on mobile the layout shows the list instead and hides this.
  let creating = $state(false);

  async function start() {
    if (creating) return;
    creating = true;
    try {
      const t = await createThread();
      await goto(`/dashboard/chat/${t.id}`);
    } finally {
      creating = false;
    }
  }
</script>

<svelte:head>
  <title>Chat · Nexus</title>
</svelte:head>

<div class="empty" role="status">
  <span class="empty__glyph" aria-hidden="true"></span>
  <h1 class="empty__title">Your agents, one chat away</h1>
  <p class="empty__sub">
    Pick a conversation from the list, or start a new one. Agents can fan out into
    parallel sub-agents and keep working in the background.
  </p>
  <Button variant="primary" onclick={start} loading={creating}>Start a new chat</Button>
</div>

<style>
  .empty {
    display: flex;
    flex: 1 1 auto;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-3);
    padding: var(--sp-6);
    text-align: center;
  }
  .empty__glyph {
    width: 64px;
    height: 64px;
    border-radius: var(--r-full);
    background: color-mix(in srgb, var(--accent) 18%, transparent);
    position: relative;
    margin-bottom: var(--sp-2);
  }
  .empty__glyph::after {
    content: '';
    position: absolute;
    inset: 18px;
    border-radius: var(--r-full);
    background: var(--accent);
  }
  .empty__title {
    margin: 0;
    font-size: var(--fs-xl);
    font-weight: 600;
    color: var(--text);
  }
  .empty__sub {
    margin: 0;
    max-width: 44ch;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
</style>
