// Chat plumbing shared by the dashboard layout and the conversation page:
//  - a Svelte context slot for the single app-wide SyncClient, and
//  - a streaming client for the OpenAI-compatible gateway endpoint.
//
// Source-of-truth model: the transcript lives in the sync log (IndexedDB via
// syncClient). POST /v1/chat/completions only *triggers* generation and streams
// tokens for a live preview bubble; the hub appends the canonical user and
// assistant messages as sync_events, which the UI renders. So this module never
// persists messages itself — it just drives the request and reports deltas.

import { getContext, setContext } from 'svelte';
import type { SyncClient } from '$lib/sync';
import { getSession } from '../../(auth)/session';

// ---- SyncClient context --------------------------------------------------

const SYNC_KEY = Symbol('nexus.syncClient');

/** Publish the app-wide SyncClient so child routes can subscribe to it. */
export function provideSyncClient(client: SyncClient): void {
  setContext(SYNC_KEY, client);
}

/** Read the SyncClient provided by the dashboard layout. */
export function useSyncClient(): SyncClient {
  const client = getContext<SyncClient | undefined>(SYNC_KEY);
  if (!client) {
    throw new Error('SyncClient not found in context — is the dashboard layout mounted?');
  }
  return client;
}

// ---- model selection -----------------------------------------------------

export interface ModelOption {
  id: string;
  label: string;
}

/** A small curated default set; the gateway accepts any upstream-known id. */
export const MODELS: ModelOption[] = [
  { id: 'gpt-4o-mini', label: 'GPT-4o mini' },
  { id: 'gpt-4o', label: 'GPT-4o' },
  { id: 'claude-3-5-sonnet', label: 'Claude 3.5 Sonnet' },
  { id: 'llama-3.1-70b', label: 'Llama 3.1 70B' },
  { id: 'deepseek-chat', label: 'DeepSeek Chat' }
];

export const DEFAULT_MODEL = MODELS[0].id;

const MODEL_KEY = 'nexus.model';

export function loadPreferredModel(): string {
  if (typeof localStorage === 'undefined') return DEFAULT_MODEL;
  const saved = localStorage.getItem(MODEL_KEY);
  return saved && MODELS.some((m) => m.id === saved) ? saved : DEFAULT_MODEL;
}

export function savePreferredModel(id: string): void {
  if (typeof localStorage === 'undefined') return;
  try {
    localStorage.setItem(MODEL_KEY, id);
  } catch {
    /* best-effort */
  }
}

// ---- streaming completion ------------------------------------------------

/** OpenAI-compatible message shape the gateway consumes. */
export interface ChatMessage {
  role: 'system' | 'user' | 'assistant';
  content: string;
}

export interface StreamArgs {
  threadId: string;
  model: string;
  messages: ChatMessage[];
  /**
   * Client-assigned id for the user message. Sent so the hub persists the user
   * turn under the same id the UI echoed optimistically — the confirming
   * sync_event then replaces the pending bubble instead of duplicating it.
   */
  messageId?: string;
  /** Called with each incremental text delta. */
  onDelta: (text: string) => void;
  /** Abort the in-flight request (e.g. navigating away). */
  signal?: AbortSignal;
}

/** Thrown for a failed completion; `message` is safe to surface to the user. */
export class ChatError extends Error {
  readonly status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = 'ChatError';
    this.status = status;
  }
}

function errorForStatus(status: number): string {
  if (status === 401) return 'Your session expired. Please sign in again.';
  if (status === 402) return 'Out of credits. Top up or add your own API key to continue.';
  if (status === 429) return 'Rate limited. Give it a moment and try again.';
  if (status >= 500) return 'The model gateway had a problem. Please try again.';
  return 'Could not reach the model. Please try again.';
}

/**
 * POST /v1/chat/completions with SSE streaming. Resolves with the full assistant
 * text once the stream ends; rejects with ChatError on transport/HTTP failure.
 * `thread_id` is attached so the hub can route generated events back to the
 * right thread's sync log.
 */
export async function streamChatCompletion(args: StreamArgs): Promise<string> {
  const token = getSession()?.token;
  let res: Response;
  try {
    res = await fetch('/v1/chat/completions', {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        accept: 'text/event-stream',
        ...(token ? { authorization: `Bearer ${token}` } : {})
      },
      body: JSON.stringify({
        model: args.model,
        stream: true,
        thread_id: args.threadId,
        ...(args.messageId ? { message_id: args.messageId } : {}),
        messages: args.messages
      }),
      signal: args.signal
    });
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw e;
    throw new ChatError('Network error — check your connection and try again.', 0);
  }

  if (!res.ok || !res.body) {
    throw new ChatError(errorForStatus(res.status), res.status);
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let full = '';

  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });

      let sep: number;
      // SSE events are separated by a blank line.
      while ((sep = buffer.indexOf('\n\n')) >= 0) {
        const event = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        for (const line of event.split('\n')) {
          const trimmed = line.trim();
          if (!trimmed.startsWith('data:')) continue;
          const data = trimmed.slice(5).trim();
          if (data === '[DONE]') return full;
          const delta = extractDelta(data);
          if (delta) {
            full += delta;
            args.onDelta(delta);
          }
        }
      }
    }
  } finally {
    reader.releaseLock();
  }
  return full;
}

/** Pull the text delta out of one OpenAI-style SSE data payload. */
function extractDelta(data: string): string {
  try {
    const json = JSON.parse(data) as {
      choices?: Array<{ delta?: { content?: unknown }; message?: { content?: unknown } }>;
    };
    const choice = json.choices?.[0];
    const content = choice?.delta?.content ?? choice?.message?.content;
    return typeof content === 'string' ? content : '';
  } catch {
    return '';
  }
}
