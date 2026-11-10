<script lang="ts">
  import { tick } from 'svelte';
  import { page } from '$app/stores';
  import MessageBubble from '$lib/components/MessageBubble.svelte';
  import SubAgentCard from '$lib/components/SubAgentCard.svelte';
  import Textarea from '$lib/components/Textarea.svelte';
  import Button from '$lib/components/Button.svelte';
  import type { StoredMessage, StatusPayload, SubAgentState } from '$lib/sync';
  import { threads } from '../threads';
  import {
    useSyncClient,
    streamChatCompletion,
    ChatError,
    MODELS,
    loadPreferredModel,
    savePreferredModel,
    type ChatMessage
  } from '../chat';

  const sync = useSyncClient();
  const threadId = $derived($page.params.threadId ?? '');
  const title = $derived($threads.find((t) => t.id === threadId)?.title ?? 'Chat');

  // --- live transcript (source of truth = sync log / IndexedDB) -----------
  let messages = $state<StoredMessage[]>([]);
  $effect(() => {
    // Re-subscribe whenever the open thread changes.
    const store = sync.messages(threadId);
    const unsub = store.subscribe((rows) => (messages = rows));
    return unsub;
  });

  // --- sub-agent progress + thread status ---------------------------------
  let subAgents = $state<Map<string, SubAgentState>>(new Map());
  let statuses = $state<Map<string, StatusPayload>>(new Map());
  $effect(() => sync.stores.subAgents.subscribe((m) => (subAgents = m)));
  $effect(() => sync.stores.threadStatus.subscribe((m) => (statuses = m)));

  const threadSubAgents = $derived(
    [...subAgents.values()]
      .filter((s) => s.threadId === threadId)
      .sort((a, b) => a.updatedAt - b.updatedAt)
  );
  const threadState = $derived(statuses.get(threadId)?.state ?? 'idle');

  // --- composer -----------------------------------------------------------
  let draft = $state('');
  let model = $state(loadPreferredModel());
  let sending = $state(false);
  let streaming = $state(false);
  let streamingText = $state('');
  let streamErr = $state('');
  let abort: AbortController | null = null;

  $effect(() => savePreferredModel(model));

  // Cancel any in-flight generation when leaving the thread.
  $effect(() => {
    void threadId;
    return () => abort?.abort();
  });

  const busy = $derived(sending || streaming);
  // Show a typing indicator while the assistant is working but hasn't streamed
  // any visible text yet.
  const typing = $derived(
    busy ? streamingText.length === 0 : threadState === 'thinking' || threadState === 'streaming'
  );

  function mapRole(role: StoredMessage['role']): ChatMessage['role'] {
    if (role === 'user') return 'user';
    if (role === 'system') return 'system';
    return 'assistant'; // assistant + subagent fold into assistant turns
  }

  /** Build the model context from the confirmed transcript plus the new turn. */
  function buildHistory(excludeId: string, nextUserText: string): ChatMessage[] {
    const prior = messages
      .filter((m) => m.id !== excludeId && !m.failed && m.content)
      .map((m) => ({ role: mapRole(m.role), content: m.content }));
    prior.push({ role: 'user', content: nextUserText });
    return prior.slice(-40); // keep the payload small for the modest VPS
  }

  async function send() {
    const text = draft.trim();
    if (!text || busy) return;

    const id = newId();
    streamErr = '';
    sending = true;
    // Optimistic echo so the user's message appears instantly.
    await sync.echoLocalMessage({ id, threadId, role: 'user', content: text });
    const history = buildHistory(id, text);
    draft = '';

    streaming = true;
    streamingText = '';
    abort = new AbortController();
    try {
      await streamChatCompletion({
        threadId,
        model,
        messages: history,
        messageId: id,
        signal: abort.signal,
        onDelta: (t) => (streamingText += t)
      });
      // The hub appends the canonical user + assistant messages to the sync log
      // (the user turn under `id`, replacing the optimistic echo), which arrive
      // via `messages`; drop the transient preview bubble.
    } catch (e) {
      if ((e as Error)?.name === 'AbortError') return;
      streamErr = e instanceof ChatError ? e.message : 'Something went wrong. Please try again.';
      await sync.markMessageFailed(id);
    } finally {
      sending = false;
      streaming = false;
      streamingText = '';
      abort = null;
    }
  }

  async function retry(content: string) {
    if (busy) return;
    draft = content;
    await send();
  }

  function stop() {
    abort?.abort();
  }

  function newId(): string {
    if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) return crypto.randomUUID();
    return 'm_' + Math.random().toString(36).slice(2) + Date.now().toString(36);
  }

  function bubbleVariant(role: StoredMessage['role']): 'incoming' | 'outgoing' | 'system' {
    if (role === 'user') return 'outgoing';
    if (role === 'system') return 'system';
    return 'incoming';
  }
  function bubbleStatus(m: StoredMessage): 'sending' | 'sent' | 'failed' {
    if (m.failed) return 'failed';
    if (m.pending) return 'sending';
    return 'sent';
  }
  function author(m: StoredMessage): string | undefined {
    return m.role === 'subagent' ? 'Sub-agent' : undefined;
  }

  // --- auto-scroll --------------------------------------------------------
  let scroller = $state<HTMLDivElement | null>(null);
  let follow = true; // stick to the bottom unless the user scrolls up

  function onScroll() {
    if (!scroller) return;
    const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    follow = gap < 80;
  }

  $effect(() => {
    // Track things that grow the transcript so we re-run after each render.
    void messages.length;
    void streamingText;
    void threadSubAgents.length;
    if (!follow || !scroller) return;
    void tick().then(() => {
      if (scroller) scroller.scrollTop = scroller.scrollHeight;
    });
  });
</script>

<svelte:head>
  <title>{title} · Nexus</title>
</svelte:head>

<div class="chat">
  <header class="chat__head">
    <a class="chat__back" href="/dashboard/chat" aria-label="Back to chats">‹</a>
    <h1 class="chat__title">{title}</h1>
  </header>

  <div class="chat__stream" bind:this={scroller} onscroll={onScroll} role="log" aria-live="polite">
    {#if messages.length === 0 && !busy}
      <p class="chat__hint">Send a message to start the conversation.</p>
    {/if}

    {#each messages as m (m.id)}
      <MessageBubble
        variant={bubbleVariant(m.role)}
        status={bubbleStatus(m)}
        author={author(m)}
        timestamp={m.createdAt}
        onretry={() => retry(m.content)}
      >
        {m.content}
      </MessageBubble>
    {/each}

    {#if threadSubAgents.length > 0}
      <div class="chat__agents">
        {#each threadSubAgents as a (a.nodeId)}
          <SubAgentCard name={a.name} status={a.status} model={a.model} summary={a.summary}>
            {#if a.output}
              <pre class="chat__agent-out">{a.output}</pre>
            {:else}
              <span class="chat__agent-idle">Waiting for output…</span>
            {/if}
          </SubAgentCard>
        {/each}
      </div>
    {/if}

    {#if streaming && streamingText}
      <MessageBubble variant="incoming" status="sent" live>
        {streamingText}
      </MessageBubble>
    {:else if typing}
      <div class="chat__typing" aria-label="Assistant is typing">
        <span></span><span></span><span></span>
      </div>
    {/if}
  </div>

  {#if streamErr}
    <p class="chat__err" role="alert">{streamErr}</p>
  {/if}

  <form
    class="composer"
    onsubmit={(e) => {
      e.preventDefault();
      void send();
    }}
  >
    <select class="composer__model" bind:value={model} aria-label="Model">
      {#each MODELS as m (m.id)}
        <option value={m.id}>{m.label}</option>
      {/each}
    </select>

    <div class="composer__input">
      <Textarea
        bind:value={draft}
        placeholder="Message"
        rows={1}
        maxRows={8}
        submitOnEnter
        onsubmit={() => void send()}
      />
    </div>

    {#if streaming}
      <Button variant="danger" onclick={stop} ariaLabel="Stop generating">Stop</Button>
    {:else}
      <Button type="submit" variant="primary" disabled={!draft.trim()} loading={sending}>
        Send
      </Button>
    {/if}
  </form>
</div>

<style>
  .chat {
    display: flex;
    flex: 1 1 auto;
    flex-direction: column;
    min-height: 0;
  }

  .chat__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    height: 56px;
    padding: 0 var(--sp-4);
    border-bottom: 1px solid var(--border);
    background: var(--bg-elev);
    flex: 0 0 auto;
  }
  .chat__back {
    display: none;
    font-size: var(--fs-2xl);
    line-height: 1;
    color: var(--accent);
    text-decoration: none;
  }
  .chat__title {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .chat__stream {
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    padding: var(--sp-3) 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .chat__hint {
    margin: auto;
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }

  .chat__agents {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-2) var(--sp-4);
  }
  .chat__agent-out {
    margin: 0;
    white-space: pre-wrap;
    word-break: break-word;
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .chat__agent-idle {
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }

  .chat__typing {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    margin: 2px var(--sp-4);
    padding: var(--sp-2) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-lg);
    border-bottom-left-radius: var(--r-sm);
    width: fit-content;
  }
  .chat__typing span {
    width: 7px;
    height: 7px;
    border-radius: var(--r-full);
    background: var(--text-dim);
    animation: blink 1.2s infinite ease-in-out both;
  }
  .chat__typing span:nth-child(2) {
    animation-delay: 0.2s;
  }
  .chat__typing span:nth-child(3) {
    animation-delay: 0.4s;
  }

  .chat__err {
    margin: 0;
    padding: var(--sp-2) var(--sp-4);
    background: color-mix(in srgb, var(--err) 14%, transparent);
    color: var(--err);
    font-size: var(--fs-sm);
  }

  .composer {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-4);
    border-top: 1px solid var(--border);
    background: var(--bg-elev);
    flex: 0 0 auto;
  }
  .composer__model {
    flex: none;
    height: 40px;
    max-width: 150px;
    padding: 0 var(--sp-2);
    background: var(--bg-input);
    color: var(--text);
    border: 1px solid transparent;
    border-radius: var(--r-md);
    font-family: var(--font);
    font-size: var(--fs-sm);
    cursor: pointer;
  }
  .composer__model:focus {
    outline: none;
    border-color: var(--accent);
  }
  .composer__input {
    flex: 1 1 auto;
    min-width: 0;
  }

  @media (max-width: 720px) {
    .chat__back {
      display: inline;
    }
    .composer__model {
      max-width: 110px;
    }
  }

  @keyframes blink {
    0%,
    80%,
    100% {
      opacity: 0.3;
      transform: translateY(0);
    }
    40% {
      opacity: 1;
      transform: translateY(-2px);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .chat__typing span {
      animation: none;
    }
  }
</style>
