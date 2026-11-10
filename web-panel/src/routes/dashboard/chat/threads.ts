// Thread list state for the chat sidebar.
//
// Threads come from the nx-hub `httpapi` module (REST: GET/POST /api/threads,
// mirroring contracts.Thread). Previews, timestamps and unread markers are
// derived locally from the durable sync log (IndexedDB) so the sidebar stays
// correct offline and updates live as sync_events arrive — no extra polling.

import { readable, writable, derived, type Readable } from 'svelte/store';
import { liveQuery } from 'dexie';
import { db } from '$lib/sync';
import type { StoredMessage } from '$lib/sync';
import { getSession } from '../../(auth)/session';

/** Mirrors contracts.Thread on the wire (JSON uses lowercase field names). */
export interface ThreadSummary {
  id: string;
  title: string;
  createdAt: number; // epoch ms
}

/** Live-derived display metadata for one thread. */
export interface ThreadMeta {
  preview: string;
  updatedAt: number; // epoch ms of the most recent message
  lastSeq: number; // seq_id of the most recent synced message (0 if local-only)
  incoming: boolean; // true when the latest message is not from the user
}

// ---- thread collection ---------------------------------------------------

const _threads = writable<ThreadSummary[]>([]);
/** All known threads (server + optimistic), unsorted. */
export const threads: Readable<ThreadSummary[]> = { subscribe: _threads.subscribe };

function authHeaders(): Record<string, string> {
  const token = getSession()?.token;
  return token ? { authorization: `Bearer ${token}` } : {};
}

function toSummary(raw: unknown): ThreadSummary | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  const id = o.id ?? o.ID;
  if (typeof id !== 'string' || !id) return null;
  const created = o.createdAt ?? o.created_at ?? o.CreatedAt;
  let createdAt = Date.now();
  if (typeof created === 'number') createdAt = created < 1e12 ? created * 1000 : created;
  else if (typeof created === 'string') {
    const t = Date.parse(created);
    if (!Number.isNaN(t)) createdAt = t;
  }
  const title = (o.title ?? o.Title);
  return { id, title: typeof title === 'string' && title ? title : 'New chat', createdAt };
}

/** Load the signed-in user's threads from the API. Safe to call repeatedly. */
export async function loadThreads(): Promise<void> {
  let res: Response;
  try {
    res = await fetch('/api/threads', { headers: authHeaders() });
  } catch {
    return; // offline — keep whatever is in the store (incl. optimistic ones)
  }
  if (!res.ok) return;

  let data: unknown;
  try {
    data = await res.json();
  } catch {
    return;
  }
  const list = Array.isArray(data)
    ? data
    : data && typeof data === 'object' && Array.isArray((data as { threads?: unknown }).threads)
      ? (data as { threads: unknown[] }).threads
      : [];

  const parsed = list.map(toSummary).filter((t): t is ThreadSummary => t !== null);
  // Merge with any optimistic threads the server hasn't acknowledged yet.
  _threads.update((existing) => {
    const seen = new Set(parsed.map((t) => t.id));
    const optimistic = existing.filter((t) => !seen.has(t.id));
    return [...parsed, ...optimistic];
  });
}

/**
 * Create a thread. Tries the API first; if that is unavailable we fall back to
 * an optimistic local thread so the user can start typing immediately — the
 * first message carries `thread_id`, letting the hub materialise it server-side.
 */
export async function createThread(title = 'New chat'): Promise<ThreadSummary> {
  try {
    const res = await fetch('/api/threads', {
      method: 'POST',
      headers: { 'content-type': 'application/json', ...authHeaders() },
      body: JSON.stringify({ title })
    });
    if (res.ok) {
      const summary = toSummary(await res.json());
      if (summary) {
        _threads.update((t) => [summary, ...t.filter((x) => x.id !== summary.id)]);
        return summary;
      }
    }
  } catch {
    // fall through to optimistic creation
  }

  const local: ThreadSummary = { id: newId(), title, createdAt: Date.now() };
  _threads.update((t) => [local, ...t]);
  return local;
}

/** Drop a thread from the local list (e.g. an empty optimistic one). */
export function forgetThread(id: string): void {
  _threads.update((t) => t.filter((x) => x.id !== id));
}

function newId(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) return crypto.randomUUID();
  return 'th_' + Math.random().toString(36).slice(2) + Date.now().toString(36);
}

// ---- live previews from the sync log -------------------------------------

/** How many recent messages to scan when deriving per-thread previews. */
const PREVIEW_SCAN = 600;

/** Collapse whitespace and clip a message body for a one-line preview. */
function toPreview(content: string): string {
  const s = content.replace(/\s+/g, ' ').trim();
  return s.length > 120 ? s.slice(0, 119) + '…' : s;
}

/**
 * Readable Map<threadId, ThreadMeta> derived live from IndexedDB. One liveQuery
 * over the recent tail of the message log, reduced to the latest message per
 * thread — cheap for a single-VPS workload and fully reactive.
 */
export function threadMetaStore(): Readable<Map<string, ThreadMeta>> {
  const obs = liveQuery(() =>
    db.messages.orderBy('createdAt').reverse().limit(PREVIEW_SCAN).toArray()
  );
  return readable<Map<string, ThreadMeta>>(new Map(), (set) => {
    const sub = obs.subscribe({
      next: (rows: StoredMessage[]) => {
        const map = new Map<string, ThreadMeta>();
        for (const m of rows) {
          // rows are newest-first; the first one seen per thread is the latest.
          if (map.has(m.threadId)) continue;
          map.set(m.threadId, {
            preview: m.content ? toPreview(m.content) : '',
            updatedAt: m.createdAt,
            lastSeq: m.seqId ?? 0,
            incoming: m.role !== 'user'
          });
        }
        set(map);
      },
      error: () => set(new Map())
    });
    return () => sub.unsubscribe();
  });
}

// ---- unread tracking -----------------------------------------------------

const LAST_READ_KEY = 'nexus.lastRead';

function loadLastRead(): Record<string, number> {
  if (typeof localStorage === 'undefined') return {};
  try {
    const raw = localStorage.getItem(LAST_READ_KEY);
    return raw ? (JSON.parse(raw) as Record<string, number>) : {};
  } catch {
    return {};
  }
}

const _lastRead = writable<Record<string, number>>(loadLastRead());
if (typeof localStorage !== 'undefined') {
  _lastRead.subscribe((m) => {
    try {
      localStorage.setItem(LAST_READ_KEY, JSON.stringify(m));
    } catch {
      /* storage full / unavailable — unread is best-effort */
    }
  });
}

/** Mark a thread read up to the given seq_id (monotonic). */
export function markRead(threadId: string, seq: number): void {
  _lastRead.update((m) => (seq > (m[threadId] ?? 0) ? { ...m, [threadId]: seq } : m));
}

/**
 * Readable Map<threadId, 1> for threads whose latest incoming message is newer
 * than the last read marker. ThreadListItem renders a count badge; with a
 * single-message horizon we signal presence as `1` ("has unread").
 */
export function unreadStore(meta: Readable<Map<string, ThreadMeta>>): Readable<Map<string, number>> {
  return derived([meta, _lastRead], ([$meta, $read]) => {
    const out = new Map<string, number>();
    for (const [id, m] of $meta) {
      if (m.incoming && m.lastSeq > ($read[id] ?? 0)) out.set(id, 1);
    }
    return out;
  });
}
