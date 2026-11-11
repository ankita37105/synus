// A one-shot hand-off of text to the new-chat composer (never sent automatically).
let pending = '';
export const prefill = {
	set(text: string) {
		pending = text;
	},
	take(): string {
		const t = pending;
		pending = '';
		return t;
	}
};
