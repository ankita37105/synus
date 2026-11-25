// ComposerV2 with `transcribe`: a recording becomes editable text (never sent); failures show the hub message.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ComposerV2 from './ComposerV2.svelte';
import type { MediaRecorderLike, RecorderEnv } from './recorder';
import { toast } from '$lib/state/toast.svelte';

class FakeMR implements MediaRecorderLike {
	state: 'inactive' | 'recording' | 'paused' = 'inactive';
	mimeType = 'audio/webm';
	ondataavailable: ((e: { data: Blob }) => void) | null = null;
	onstop: (() => void) | null = null;
	onerror: ((e: unknown) => void) | null = null;
	constructor(_s: MediaStream) {}
	start() {
		this.state = 'recording';
	}
	stop() {
		this.state = 'inactive';
		this.ondataavailable?.({ data: new Blob([new Uint8Array(64)], { type: 'audio/webm' }) });
		this.onstop?.();
	}
}
const env: RecorderEnv = { getUserMedia: async () => ({ getTracks: () => [] }) as unknown as MediaStream, MediaRecorder: FakeMR };

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
	toast.items = [];
});
const settle = async () => {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		await tick();
		await new Promise((r) => setTimeout(r, 0));
	}
};
const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
const input = () => q('composer-v2-input') as HTMLTextAreaElement;
function show(props: Record<string, unknown>) {
	comps.push(mount(ComposerV2, { target: document.body, props: { botName: 'Gus', onsend: () => {}, micEnv: env, ...props } as any }));
	flushSync();
}
async function record() {
	(q('mic-button') as HTMLButtonElement).click();
	await settle();
	(q('mic-button') as HTMLButtonElement).click();
	await settle();
}

describe('ComposerV2 transcribe', () => {
	it('puts the transcript in the field as editable text and does not send', async () => {
		const onsend = vi.fn();
		const transcribe = vi.fn(async (_b: Blob) => 'summarise the pull requests');
		show({ onsend, transcribe });
		await record();
		expect(transcribe).toHaveBeenCalledTimes(1);
		expect(transcribe.mock.calls[0]![0]).toBeInstanceOf(Blob);
		expect(input().value).toBe('summarise the pull requests');
		expect(onsend).not.toHaveBeenCalled();
		expect(q('composer-v2-files')).toBeNull();
	});
	it('shows Transcribing while it waits', async () => {
		let done!: (s: string) => void;
		show({ transcribe: () => new Promise<string>((r) => (done = r)) });
		await record();
		expect(q('composer-v2-transcribing')?.textContent).toContain('Transcribing');
		done('hi');
		await settle();
		expect(q('composer-v2-transcribing')).toBeNull();
		expect(input().value).toBe('hi');
	});
	it('shows the hub message and a toast on failure, leaving the field empty', async () => {
		show({
			transcribe: async () => {
				throw new Error('Add an OpenAI or Groq key in Settings to transcribe audio');
			}
		});
		await record();
		expect(q('composer-v2-note')?.textContent).toContain('Add an OpenAI or Groq key');
		expect(toast.items.at(-1)?.text).toContain('Add an OpenAI or Groq key');
		expect(input().value).toBe('');
	});
	it('without transcribe the recording is still attached as a file', async () => {
		show({});
		await record();
		expect(q('composer-v2-files')).not.toBeNull();
	});
});
