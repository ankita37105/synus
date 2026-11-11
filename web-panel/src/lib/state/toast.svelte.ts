import { errMessage } from '$lib/api/client';

export interface ToastItem {
	id: number;
	variant: 'info' | 'ok' | 'warn' | 'err';
	text: string;
}

interface Timer {
	handle: ReturnType<typeof setTimeout> | null;
	remaining: number;
	started: number;
}

class Toasts {
	items = $state<ToastItem[]>([]);
	private n = 0;
	private timers = new Map<number, Timer>();

	push(variant: ToastItem['variant'], text: string) {
		const id = ++this.n;
		this.items = [...this.items.slice(-3), { id, variant, text }];
		// auto-dismiss: errors linger a little longer so they can be read
		this.arm(id, variant === 'err' ? 8000 : 4500);
		return id;
	}
	private arm(id: number, ms: number) {
		const t: Timer = { handle: null, remaining: ms, started: Date.now() };
		t.handle = setTimeout(() => this.dismiss(id), ms);
		this.timers.set(id, t);
	}
	/** Hovering or focusing a toast stops its countdown (WCAG 2.2.1). */
	pause(id: number) {
		const t = this.timers.get(id);
		if (!t || t.handle === null) return;
		clearTimeout(t.handle);
		t.handle = null;
		t.remaining = Math.max(1500, t.remaining - (Date.now() - t.started));
	}
	resume(id: number) {
		const t = this.timers.get(id);
		if (!t || t.handle !== null) return;
		t.started = Date.now();
		t.handle = setTimeout(() => this.dismiss(id), t.remaining);
	}
	dismiss(id: number) {
		const t = this.timers.get(id);
		if (t?.handle) clearTimeout(t.handle);
		this.timers.delete(id);
		this.items = this.items.filter((x) => x.id !== id);
	}
	info = (t: string) => this.push('info', t);
	ok = (t: string) => this.push('ok', t);
	warn = (t: string) => this.push('warn', t);
	/** Accepts a string or any thrown value; shows the hub's real message. */
	err = (e: unknown) => this.push('err', typeof e === 'string' ? e : errMessage(e));
}

export const toast = new Toasts();
