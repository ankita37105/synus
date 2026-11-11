import { errMessage } from '$lib/api/client';

export interface ToastItem {
	id: number;
	variant: 'info' | 'ok' | 'warn' | 'err';
	text: string;
}

class Toasts {
	items = $state<ToastItem[]>([]);
	private n = 0;

	push(variant: ToastItem['variant'], text: string) {
		const id = ++this.n;
		this.items = [...this.items.slice(-3), { id, variant, text }];
		// auto-dismiss: errors linger a little longer so they can be read
		setTimeout(() => this.dismiss(id), variant === 'err' ? 8000 : 4500);
		return id;
	}
	dismiss(id: number) {
		this.items = this.items.filter((t) => t.id !== id);
	}
	info = (t: string) => this.push('info', t);
	ok = (t: string) => this.push('ok', t);
	warn = (t: string) => this.push('warn', t);
	/** Accepts a string or any thrown value; shows the hub's real message. */
	err = (e: unknown) => this.push('err', typeof e === 'string' ? e : errMessage(e));
}

export const toast = new Toasts();
