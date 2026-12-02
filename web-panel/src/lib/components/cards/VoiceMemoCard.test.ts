import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';

vi.mock('$lib/api', () => ({
	fetchBlob: vi.fn(async () => new Blob([new Uint8Array(8)], { type: 'application/octet-stream' })),
	fileUrl: (id: string) => `/api/files/${id}/download`
}));
import VoiceMemo from './VoiceMemo.svelte';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});
const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
function show(props: Record<string, unknown> = {}) {
	comps.push(mount(VoiceMemo, { target: document.body, props: { id: 'f1', name: 'voice.webm', transcript: 'hello world', durationMs: 138_000, ...props } }));
	flushSync();
}

describe('VoiceMemo', () => {
	it('shows the bars, the length and the transcript', () => {
		show();
		expect(document.querySelectorAll('[data-testid="voice-memo-wave"] > span')).toHaveLength(48);
		expect(q('voice-memo-time')?.textContent).toBe('2:18');
		expect(q('voice-memo-transcript')?.textContent).toContain('hello world');
		expect(q('voice-memo-play')?.getAttribute('aria-label')).toBe('Play voice memo');
	});
	it('cycles the speed 1x, 1.5x, 2x', async () => {
		show();
		const b = q('voice-memo-speed')!;
		expect(b.textContent).toBe('1×');
		b.click();
		await tick();
		expect(b.textContent).toBe('1.5×');
		b.click();
		await tick();
		expect(b.textContent).toBe('2×');
		b.click();
		await tick();
		expect(b.textContent).toBe('1×');
	});
	it('collapses the transcript', async () => {
		show();
		q('voice-memo-toggle')!.click();
		await tick();
		expect(q('voice-memo-transcript')).toBeNull();
		q('voice-memo-toggle')!.click();
		await tick();
		expect(q('voice-memo-transcript')).not.toBeNull();
	});
	it('says so when there is no transcript', () => {
		show({ transcript: '' });
		expect(q('voice-memo-transcript')?.textContent).toContain('No transcript');
	});
	it('the very first Play tap loads the file and plays it', async () => {
		// an observer that never fires: the tap itself has to start the load
		vi.stubGlobal('IntersectionObserver', class { observe() {} disconnect() {} });
		URL.createObjectURL = vi.fn(() => 'blob:x');
		URL.revokeObjectURL = vi.fn();
		const play = vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined);
		show();
		q('voice-memo-play')!.click();
		await vi.waitFor(() => expect(play).toHaveBeenCalledTimes(1));
		vi.unstubAllGlobals();
		play.mockRestore();
	});
});
