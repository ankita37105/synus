import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import MessageBubble from '$lib/components/MessageBubble.svelte';
import { live } from '$lib/state/live.svelte';
import type { Message, Task } from '$lib/api/types';

// MessageBubble reads page.url.hash (message links); the real $app/state needs a SvelteKit client
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/'), params: {}, route: { id: null }, status: 200, error: null, data: {}, state: {}, form: null },
	navigating: { to: null },
	updated: { current: false, check: async () => false }
}));

const msg = (over: Partial<Message> = {}): Message => ({
	id: 'a1', thread_id: 't1', role: 'assistant', content: '', task_id: 'k1', created_at: 5, ...over
});
let comp: ReturnType<typeof mount> | undefined;
function show(m: Message, props: { canRetry?: boolean; onretry?: () => void; hideError?: boolean } = {}) {
	comp = mount(MessageBubble, { target: document.body, props: { message: m, ...props } });
	flushSync();
}
afterEach(() => {
	if (comp) unmount(comp);
	comp = undefined;
	document.body.innerHTML = '';
	live.reset();
});

describe('MessageBubble empty replies', () => {
	it('shows a muted "No response" with Retry only (no Copy)', () => {
		show(msg(), { canRetry: true, onretry: () => {} });
		expect(document.querySelector('[data-testid="no-response"]')?.textContent).toBe('No response');
		expect(document.querySelector('[aria-label="Retry"]')).not.toBeNull();
		expect(document.querySelector('[aria-label="Copy reply"]')).toBeNull();
	});

	it('shows the task error inline when the task failed recently', () => {
		const now = Math.floor(Date.now() / 1000);
		live.tasks.k1 = { id: 'k1', thread_id: 't1', node_id: 'cloud', title: 'x', status: 'failed', mode: 'fast', model: 'm', started_at: now - 60, finished_at: now - 30, steps_done: 0, error: 'The model declined to answer' } as Task;
		show(msg());
		expect(document.querySelector('[data-testid="no-response-error"]')?.textContent).toContain('declined');
	});

	it('clears an error only when the chat says the user got past it (hideError)', () => {
		live.tasks.k1 = { id: 'k1', thread_id: 't1', node_id: 'cloud', title: 'x', status: 'failed', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, error: 'The model declined to answer' } as Task;
		show(msg(), { hideError: true });
		expect(document.querySelector('[data-testid="no-response-error"]')).toBeNull();
	});

	it('keeps an old error when nothing cleared it (the user never saw it)', () => {
		live.tasks.k1 = { id: 'k1', thread_id: 't1', node_id: 'cloud', title: 'x', status: 'failed', mode: 'fast', model: 'm', started_at: 1, steps_done: 0, error: 'The model declined to answer' } as Task;
		show(msg());
		expect(document.querySelector('[data-testid="no-response-error"]')).not.toBeNull();
	});

	it('streaming with only thinking shows a collapsed, toggleable trace', () => {
		live.thinking.a1 = 'pondering';
		show(msg({ streaming: true }));
		const btn = document.querySelector('[data-testid="thinking"] button') as HTMLButtonElement;
		expect(btn.textContent).toContain('Thinking');
		expect(btn.getAttribute('aria-expanded')).toBe('false');
		expect(document.querySelector('[data-testid="thinking-trace"]')).toBeNull();
		btn.click();
		flushSync();
		expect(btn.getAttribute('aria-expanded')).toBe('true');
		expect(document.querySelector('[data-testid="thinking-trace"]')?.textContent).toBe('pondering');
	});

	it('keeps the trace as "Thought for a moment" once the answer arrives', () => {
		live.thinking.a1 = 'pondering';
		show(msg({ content: 'Hi', streaming: true }));
		expect(document.querySelector('[data-testid="thinking"] button')?.textContent).toContain('Thought for a moment');
		expect(document.querySelector('[data-testid="no-response"]')).toBeNull();
	});
});
