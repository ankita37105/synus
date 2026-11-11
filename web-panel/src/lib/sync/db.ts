// Dexie (IndexedDB) store for the replayable event log. One database per user
// (`synus-sync-<userId>`) so accounts on a shared browser never see each other's
// data. Only events are stored here: no secrets of any kind ever touch IndexedDB.
import Dexie, { type Table } from 'dexie';
import type { StoredEvent } from './types';

interface MetaRow {
	key: string;
	value: number;
}
const LAST_SEQ_KEY = 'last_seq_id';
const KEEP_EVENTS = 4000;

export class SynusDB extends Dexie {
	events!: Table<StoredEvent, number>;
	meta!: Table<MetaRow, string>;

	constructor(name: string) {
		super(name);
		this.version(1).stores({
			events: 'seqId, threadId, kind',
			meta: 'key'
		});
	}

	async getLastSeqId(): Promise<number> {
		return (await this.meta.get(LAST_SEQ_KEY))?.value ?? 0;
	}

	async persist(batch: StoredEvent[]): Promise<void> {
		if (batch.length === 0) return;
		const top = Math.max(...batch.map((e) => e.seqId));
		await this.transaction('rw', this.events, this.meta, async () => {
			await this.events.bulkPut(batch);
			const cur = (await this.meta.get(LAST_SEQ_KEY))?.value ?? 0;
			if (top > cur) await this.meta.put({ key: LAST_SEQ_KEY, value: top });
		});
	}

	async getEvent(seqId: number): Promise<StoredEvent | undefined> {
		return this.events.get(seqId);
	}

	async loadAll(): Promise<StoredEvent[]> {
		return this.events.orderBy('seqId').toArray();
	}

	/** Keep the log bounded; the REST API remains the source of truth for old history. */
	async prune(): Promise<void> {
		const n = await this.events.count();
		if (n <= KEEP_EVENTS * 1.5) return;
		const cutoff = (await this.events.orderBy('seqId').offset(n - KEEP_EVENTS).first())?.seqId;
		if (cutoff != null) await this.events.where('seqId').below(cutoff).delete();
	}

	async clearAll(): Promise<void> {
		await this.transaction('rw', this.events, this.meta, async () => {
			await this.events.clear();
			await this.meta.clear();
		});
	}
}

export function dbNameFor(userId: string): string {
	return `synus-sync-${userId}`;
}
