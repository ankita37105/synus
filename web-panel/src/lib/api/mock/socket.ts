// The mock sync WebSocket (used by $lib/sync/syncClient.ts in mock mode): replays missed events
// after `last_seq_id`, then pushes every new event of the signed-in user (see emit() in ./state.ts).
import { events, listeners, type MockEvent } from './state';
import { authenticate } from './auth';

export class MockSocket {
	readyState = 0;
	onopen: ((e: Event) => void) | null = null;
	onmessage: ((e: MessageEvent) => void) | null = null;
	onclose: ((e: CloseEvent) => void) | null = null;
	onerror: ((e: Event) => void) | null = null;
	private userId: string | undefined;
	private off: (() => void) | null = null;

	/** Authenticates with the session cookie, like a same-origin WebSocket upgrade. */
	constructor() {
		setTimeout(async () => {
			const a = await authenticate();
			if (!a || a.user.suspended) return this.close();
			this.userId = a.user.id;
			this.readyState = 1;
			this.onopen?.(new Event('open'));
		}, 40);
	}
	private deliver(es: MockEvent[]) {
		const frames = es.map((e) => ({
			seq_id: e.seq_id,
			thread_id: e.thread_id,
			kind: e.kind,
			payload: e.payload,
			created_at: new Date(e.created_at).toISOString()
		}));
		this.onmessage?.({ data: JSON.stringify(frames) } as MessageEvent);
	}
	send(data: string) {
		const { last_seq_id = 0 } = JSON.parse(data) as { last_seq_id?: number };
		const mine = events.filter((e) => e.user_id === this.userId);
		// like the hub: announce the head first, then replay what the client missed
		const head = mine.reduce((m, e) => Math.max(m, e.seq_id), 0);
		this.onmessage?.({ data: JSON.stringify({ head_seq_id: head }) } as MessageEvent);
		const missed = mine.filter((e) => e.seq_id > last_seq_id);
		if (missed.length) this.deliver(missed);
		const l = (e: MockEvent) => e.user_id === this.userId && this.deliver([e]);
		listeners.add(l);
		this.off = () => listeners.delete(l);
	}
	close() {
		if (this.readyState === 3) return;
		this.readyState = 3;
		this.off?.();
		this.onclose?.({} as CloseEvent);
	}
}
