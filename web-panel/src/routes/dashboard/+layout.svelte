<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import { page } from '$app/stores';
  import { goto } from '$app/navigation';
  import { createSyncClient, type SyncClient } from '$lib/sync';
  import type { ConnectionStatus } from '$lib/sync';
  import ThreadListItem from '$lib/components/ThreadListItem.svelte';
  import Button from '$lib/components/Button.svelte';
  import { getSession, clearSession } from '../(auth)/session';
  import {
    threads,
    loadThreads,
    createThread,
    threadMetaStore,
    unreadStore,
    markRead,
    type ThreadMeta
  } from './chat/threads';
  import { provideSyncClient } from './chat/chat';

  let { children } = $props();

  // --- session gate -------------------------------------------------------
  const session = getSession();

  // --- sync client (single instance, shared via context) ------------------
  // Created eagerly so `provideSyncClient` runs during component init (setContext
  // must be called synchronously). It is opened/closed in the mount lifecycle.
  const sync: SyncClient = createSyncClient({ token: session?.token });
  provideSyncClient(sync);

  // --- reactive sync state ------------------------------------------------
  let status = $state<ConnectionStatus>('idle');
  const meta = threadMetaStore();
  const unread = unreadStore(meta);
  let metaMap = $state<Map<string, ThreadMeta>>(new Map());
  let unreadMap = $state<Map<string, number>>(new Map());

  $effect(() => sync.stores.status.subscribe((s) => (status = s)));
  $effect(() => meta.subscribe((m) => (metaMap = m)));
  $effect(() => unread.subscribe((u) => (unreadMap = u)));

  const activeId = $derived($page.params.threadId ?? '');

  // Keep the thread list newest-first using live message activity, falling back
  // to the thread's creation time when it has no messages yet.
  const ordered = $derived(
    [...$threads].sort((a, b) => {
      const at = metaMap.get(a.id)?.updatedAt ?? a.createdAt;
      const bt = metaMap.get(b.id)?.updatedAt ?? b.createdAt;
      return bt - at;
    })
  );

  const connection = $derived(connectionLabel(status));

  // Clear the unread marker for whichever thread is currently open.
  $effect(() => {
    if (!activeId) return;
    const m = metaMap.get(activeId);
    if (m) markRead(activeId, m.lastSeq);
  });

  let creating = $state(false);

  onMount(() => {
    if (!session) {
      void goto('/login', { replaceState: true });
      return;
    }
    void sync.open();
    void loadThreads();
  });

  onDestroy(() => {
    sync.close();
  });

  async function newChat() {
    if (creating) return;
    creating = true;
    try {
      const t = await createThread();
      await goto(`/dashboard/chat/${t.id}`);
    } finally {
      creating = false;
    }
  }

  function signOut() {
    sync.close();
    clearSession();
    void goto('/login', { replaceState: true });
  }

  function connectionLabel(s: ConnectionStatus): { text: string; tone: string } {
    switch (s) {
      case 'open':
        return { text: 'Connected', tone: 'ok' };
      case 'connecting':
        return { text: 'Connecting…', tone: 'warn' };
      case 'reconnecting':
        return { text: 'Reconnecting…', tone: 'warn' };
      case 'closed':
        return { text: 'Offline', tone: 'err' };
      default:
        return { text: 'Idle', tone: 'dim' };
    }
  }
</script>

<div class="chat-shell" data-has-thread={activeId ? 'true' : 'false'}>
  <aside class="pane" aria-label="Chats">
    <header class="pane__head">
      <div class="pane__title">
        <span class="pane__name">Chats</span>
        <span class="conn conn--{connection.tone}" title={connection.text}>
          <span class="conn__dot" aria-hidden="true"></span>
          <span class="conn__text">{connection.text}</span>
        </span>
      </div>
      <Button variant="secondary" onclick={newChat} loading={creating} ariaLabel="New chat">
        New
      </Button>
    </header>

    <nav class="pane__list" aria-label="Thread list">
      {#if ordered.length === 0}
        <p class="pane__empty">No chats yet. Start one with “New”.</p>
      {:else}
        {#each ordered as t (t.id)}
          <ThreadListItem
            title={t.title}
            preview={metaMap.get(t.id)?.preview ?? ''}
            timestamp={metaMap.get(t.id)?.updatedAt ?? t.createdAt}
            active={t.id === activeId}
            unread={unreadMap.get(t.id) ?? 0}
            avatarName={t.title}
            onselect={() => goto(`/dashboard/chat/${t.id}`)}
          />
        {/each}
      {/if}
    </nav>

    <footer class="pane__foot">
      <span class="pane__user" title={session?.user.email}>{session?.user.email ?? ''}</span>
      <button class="pane__signout" type="button" onclick={signOut}>Sign out</button>
    </footer>
  </aside>

  <section class="content" aria-label="Conversation">
    {@render children()}
  </section>
</div>

<style>
  .chat-shell {
    display: grid;
    grid-template-columns: minmax(260px, 340px) 1fr;
    flex: 1 1 auto;
    min-height: 0;
    height: 100%;
    background: var(--bg);
  }

  .pane {
    display: flex;
    flex-direction: column;
    min-height: 0;
    background: var(--bg-elev);
    border-right: 1px solid var(--border);
  }

  .pane__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    padding: var(--sp-3) var(--sp-4);
    border-bottom: 1px solid var(--border);
    flex: 0 0 auto;
  }
  .pane__title {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 0;
  }
  .pane__name {
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }

  .conn {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .conn__dot {
    width: 8px;
    height: 8px;
    border-radius: var(--r-full);
    background: var(--text-dim);
    flex: none;
  }
  .conn--ok .conn__dot {
    background: var(--ok);
  }
  .conn--warn .conn__dot {
    background: var(--warn);
    animation: pulse 1.2s ease-in-out infinite;
  }
  .conn--err .conn__dot {
    background: var(--err);
  }

  .pane__list {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: var(--sp-2);
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .pane__empty {
    margin: var(--sp-5) var(--sp-3);
    color: var(--text-dim);
    font-size: var(--fs-sm);
    text-align: center;
  }

  .pane__foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-4);
    border-top: 1px solid var(--border);
    flex: 0 0 auto;
  }
  .pane__user {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .pane__signout {
    flex: none;
    background: none;
    border: none;
    padding: 0;
    color: var(--accent);
    font: inherit;
    font-size: var(--fs-xs);
    font-weight: 500;
    cursor: pointer;
  }
  .pane__signout:hover {
    color: var(--accent-hover);
    text-decoration: underline;
  }

  .content {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--bg);
  }

  /* Telegram-style single-pane behaviour on narrow viewports: show the thread
     list, or the open conversation, but not both. */
  @media (max-width: 720px) {
    .chat-shell {
      grid-template-columns: 1fr;
    }
    .chat-shell[data-has-thread='true'] .pane {
      display: none;
    }
    .chat-shell[data-has-thread='false'] .content {
      display: none;
    }
  }

  @keyframes pulse {
    0%,
    100% {
      opacity: 1;
    }
    50% {
      opacity: 0.35;
    }
  }
</style>
