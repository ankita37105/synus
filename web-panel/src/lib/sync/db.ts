// Dexie (IndexedDB) store for offline-tolerant sync.
// Holds the durable message log plus a tiny meta table whose single row tracks
// last_seen_seq_id, so a reconnect only has to request the tail of the event log.

import Dexie, { type Table } from 'dexie';
import type { StoredMessage } from './types';

interface MetaRow {
  key: string;
  value: number;
}

const LAST_SEQ_KEY = 'last_seq_id';

export class NexusDB extends Dexie {
  messages!: Table<StoredMessage, string>;
  meta!: Table<MetaRow, string>;

  constructor(name = 'nexus-sync') {
    super(name);
    this.version(1).stores({
      // Primary key id; secondary indexes for thread views, ordering and state.
      messages: 'id, threadId, seqId, createdAt, [threadId+createdAt], pending',
      meta: 'key'
    });
  }

  async getLastSeqId(): Promise<number> {
    const row = await this.meta.get(LAST_SEQ_KEY);
    return row?.value ?? 0;
  }

  /** Advance last_seen_seq_id monotonically (never moves backwards). */
  async setLastSeqId(seqId: number): Promise<void> {
    await this.transaction('rw', this.meta, async () => {
      const current = (await this.meta.get(LAST_SEQ_KEY))?.value ?? 0;
      if (seqId > current) {
        await this.meta.put({ key: LAST_SEQ_KEY, value: seqId });
      }
    });
  }

  /** Upsert a confirmed message and advance the watermark in one transaction. */
  async applyMessage(msg: StoredMessage): Promise<void> {
    await this.transaction('rw', this.messages, this.meta, async () => {
      // Confirmed server rows clear any optimistic/pending flags on the same id.
      await this.messages.put({ ...msg, pending: 0, failed: 0 });
      const current = (await this.meta.get(LAST_SEQ_KEY))?.value ?? 0;
      if (msg.seqId > current) {
        await this.meta.put({ key: LAST_SEQ_KEY, value: msg.seqId });
      }
    });
  }

  /** Optimistic local echo before the hub confirms it (seqId 0, pending). */
  async putOptimistic(msg: Omit<StoredMessage, 'seqId' | 'pending' | 'failed'>): Promise<void> {
    await this.messages.put({ ...msg, seqId: 0, pending: 1, failed: 0 });
  }

  async markFailed(id: string): Promise<void> {
    await this.messages.update(id, { pending: 0, failed: 1 });
  }

  async messagesForThread(threadId: string): Promise<StoredMessage[]> {
    return this.messages.where('[threadId+createdAt]').between(
      [threadId, Dexie.minKey],
      [threadId, Dexie.maxKey]
    ).toArray();
  }

  async clearAll(): Promise<void> {
    await this.transaction('rw', this.messages, this.meta, async () => {
      await this.messages.clear();
      await this.meta.clear();
    });
  }
}

export const db = new NexusDB();
