import { describe, expect, it, vi } from 'vitest';
import {
	Recorder,
	classifyError,
	formatElapsed,
	isSupported,
	pickMimeType,
	voiceFile,
	type MediaRecorderLike,
	type RecorderEnv,
	type RecorderSnapshot
} from './recorder';

class FakeRecorder implements MediaRecorderLike {
	static instances: FakeRecorder[] = [];
	static isTypeSupported = (t: string) => t === 'audio/webm';
	state: 'inactive' | 'recording' | 'paused' = 'inactive';
	mimeType: string;
	ondataavailable: ((e: { data: Blob }) => void) | null = null;
	onstop: (() => void) | null = null;
	onerror: ((e: unknown) => void) | null = null;
	constructor(_s: MediaStream, o?: { mimeType?: string }) {
		this.mimeType = o?.mimeType ?? '';
		FakeRecorder.instances.push(this);
	}
	start() {
		this.state = 'recording';
	}
	stop() {
		this.state = 'inactive';
		this.ondataavailable?.({ data: new Blob(['abc'], { type: 'audio/webm' }) });
		this.onstop?.();
	}
}

function fakeStream() {
	const track = { stop: vi.fn() };
	return { stream: { getTracks: () => [track] } as unknown as MediaStream, track };
}

function setup(over: Partial<RecorderEnv> = {}, maxMs?: number) {
	FakeRecorder.instances = [];
	let t = 1000;
	let tickFn: (() => void) | null = null;
	const { stream, track } = fakeStream();
	const env: RecorderEnv = {
		getUserMedia: vi.fn(async () => stream),
		MediaRecorder: FakeRecorder,
		now: () => t,
		setInterval: (fn) => {
			tickFn = fn;
			return 1;
		},
		clearInterval: vi.fn(() => {
			tickFn = null;
		}),
		...over
	};
	const states: RecorderSnapshot[] = [];
	const onrecorded = vi.fn();
	const r = new Recorder({ env, maxMs, onchange: (s) => states.push(s), onrecorded });
	const advance = (ms: number) => {
		t += ms;
		tickFn?.();
	};
	return { r, env, states, onrecorded, advance, track, hasTimer: () => tickFn != null };
}

describe('Recorder', () => {
	it('goes idle → requesting → recording → stopping → idle and emits the blob', async () => {
		const { r, states, onrecorded, advance, track, hasTimer } = setup();
		expect(r.snapshot.state).toBe('idle');
		await r.start();
		expect(states.map((s) => s.state)).toEqual(['requesting', 'recording']);
		expect(FakeRecorder.instances[0].mimeType).toBe('audio/webm');
		advance(1200);
		expect(r.snapshot.elapsedMs).toBe(1200);
		advance(11_000);
		expect(formatElapsed(r.snapshot.elapsedMs)).toBe('0:12');
		r.stop();
		expect(states.slice(-2).map((s) => s.state)).toEqual(['stopping', 'idle']);
		expect(onrecorded).toHaveBeenCalledTimes(1);
		const [blob, ms] = onrecorded.mock.calls[0];
		expect(blob).toBeInstanceOf(Blob);
		expect(blob.type).toBe('audio/webm');
		expect(ms).toBe(12_200);
		expect(track.stop).toHaveBeenCalled();
		expect(hasTimer()).toBe(false);
	});

	it('stops by itself at the max duration', async () => {
		const { r, onrecorded, advance } = setup({}, 5000);
		await r.start();
		advance(5001);
		expect(r.snapshot.state).toBe('idle');
		expect(onrecorded).toHaveBeenCalledWith(expect.any(Blob), 5000);
	});

	it('cancel throws the recording away', async () => {
		const { r, onrecorded, track } = setup();
		await r.start();
		r.cancel();
		expect(r.snapshot.state).toBe('idle');
		expect(onrecorded).not.toHaveBeenCalled();
		expect(track.stop).toHaveBeenCalled();
	});

	it('cancel during the permission prompt releases the mic when it arrives', async () => {
		let resolve!: (s: MediaStream) => void;
		const { stream, track } = fakeStream();
		const { r } = setup({ getUserMedia: () => new Promise((res) => (resolve = res)) });
		const p = r.start();
		expect(r.snapshot.state).toBe('requesting');
		r.cancel();
		resolve(stream);
		await p;
		expect(r.snapshot.state).toBe('idle');
		expect(track.stop).toHaveBeenCalled();
		expect(FakeRecorder.instances).toHaveLength(0);
	});

	it('reports a denied permission, and can be reset', async () => {
		const err = Object.assign(new Error('no'), { name: 'NotAllowedError' });
		const { r } = setup({ getUserMedia: () => Promise.reject(err) });
		await r.start();
		expect(r.snapshot).toEqual({ state: 'error', elapsedMs: 0, error: 'denied' });
		r.reset();
		expect(r.snapshot.state).toBe('idle');
	});

	it('is unsupported without getUserMedia or MediaRecorder', async () => {
		const { r } = setup({ MediaRecorder: undefined });
		expect(r.snapshot.error).toBe('unsupported');
		await r.start();
		expect(r.snapshot.error).toBe('unsupported');
		r.reset();
		expect(r.snapshot.error).toBe('unsupported');
		expect(isSupported({})).toBe(false);
	});

	it('shows a known denied permission before the first click', async () => {
		const { r } = setup({ permission: async () => 'denied' });
		await r.checkPermission();
		expect(r.snapshot.error).toBe('denied');
	});

	it('ignores a second start while recording and a stop while idle', async () => {
		const { r, env } = setup();
		r.stop();
		await r.start();
		await r.start();
		expect(env.getUserMedia).toHaveBeenCalledTimes(1);
	});
});

describe('helpers', () => {
	it('classifies errors', () => {
		expect(classifyError({ name: 'NotAllowedError' })).toBe('denied');
		expect(classifyError({ name: 'NotFoundError' })).toBe('no-device');
		expect(classifyError(new Error('x'))).toBe('failed');
		expect(classifyError(null)).toBe('failed');
	});
	it('picks a mime type', () => {
		expect(pickMimeType(FakeRecorder)).toBe('audio/webm');
		expect(pickMimeType(undefined)).toBe('');
	});
	it('formats time', () => {
		expect(formatElapsed(0)).toBe('0:00');
		expect(formatElapsed(75_400)).toBe('1:15');
	});
	it('makes a voice file', () => {
		const f = voiceFile(new Blob(['x'], { type: 'audio/mp4' }), new Date(2026, 10, 24, 14, 12, 3));
		expect(f.name).toBe('voice-2026-11-24-141203.m4a');
		expect(f.type).toBe('audio/mp4');
	});
});
