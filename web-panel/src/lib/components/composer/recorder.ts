// Voice recording for the composer, without the UI: a small state machine around getUserMedia +
// MediaRecorder. Everything the browser provides comes in through RecorderEnv, so tests (and the
// design kit) can pass fakes. Flow: idle → requesting → recording → stopping → idle, or → error.
// Phase 4 sends the blob to the hub (POST /api/transcribe); until then it is attached as a file.

export type RecorderState = 'idle' | 'requesting' | 'recording' | 'stopping' | 'error';
/** unsupported: no getUserMedia/MediaRecorder; denied: permission refused; no-device: no mic found */
export type RecorderError = 'unsupported' | 'denied' | 'no-device' | 'failed';

export interface RecorderSnapshot {
	state: RecorderState;
	elapsedMs: number;
	error?: RecorderError;
}

/** The parts of MediaRecorder we use. */
export interface MediaRecorderLike {
	readonly state: 'inactive' | 'recording' | 'paused';
	readonly mimeType: string;
	ondataavailable: ((e: { data: Blob }) => void) | null;
	onstop: (() => void) | null;
	onerror: ((e: unknown) => void) | null;
	start(timeslice?: number): void;
	stop(): void;
}
export interface MediaRecorderCtor {
	new (stream: MediaStream, options?: { mimeType?: string }): MediaRecorderLike;
	isTypeSupported?: (type: string) => boolean;
}
export type MicPermission = 'granted' | 'denied' | 'prompt' | 'unknown';

export interface RecorderEnv {
	getUserMedia?: (c: MediaStreamConstraints) => Promise<MediaStream>;
	MediaRecorder?: MediaRecorderCtor;
	/** the current microphone permission, when the browser can tell without asking */
	permission?: () => Promise<MicPermission>;
	now?: () => number;
	setInterval?: (fn: () => void, ms: number) => unknown;
	clearInterval?: (id: unknown) => void;
}

export const DEFAULT_MAX_MS = 120_000;
const TICK_MS = 250;
const MIME_PREFS = ['audio/webm;codecs=opus', 'audio/webm', 'audio/mp4', 'audio/ogg;codecs=opus', 'audio/ogg'];

/** The real browser, or an empty env on the server (which reads as unsupported). */
export function browserEnv(): RecorderEnv {
	if (typeof window === 'undefined' || typeof navigator === 'undefined') return {};
	const md = navigator.mediaDevices;
	const MR = (globalThis as { MediaRecorder?: MediaRecorderCtor }).MediaRecorder;
	return {
		getUserMedia: md?.getUserMedia ? (c) => md.getUserMedia(c) : undefined,
		MediaRecorder: MR,
		permission: async () => {
			try {
				const p = await navigator.permissions?.query({ name: 'microphone' as PermissionName });
				return (p?.state as MicPermission) ?? 'unknown';
			} catch {
				return 'unknown';
			}
		}
	};
}

export function isSupported(env: RecorderEnv): boolean {
	return typeof env.getUserMedia === 'function' && typeof env.MediaRecorder === 'function';
}

/** The first audio type the browser can record, or '' to let it choose. */
export function pickMimeType(MR?: MediaRecorderCtor): string {
	if (!MR?.isTypeSupported) return '';
	return MIME_PREFS.find((t) => MR.isTypeSupported!(t)) ?? '';
}

/** Map a getUserMedia failure to what we tell the user. */
export function classifyError(err: unknown): RecorderError {
	const name = (err as { name?: string } | null)?.name ?? '';
	if (name === 'NotAllowedError' || name === 'SecurityError' || name === 'PermissionDeniedError') return 'denied';
	if (name === 'NotFoundError' || name === 'OverconstrainedError' || name === 'DevicesNotFoundError') return 'no-device';
	return 'failed';
}

export const ERROR_TEXT: Record<RecorderError, string> = {
	unsupported: "Voice messages aren't supported in this browser.",
	denied: "Microphone access is blocked. Allow it in your browser's site settings, then try again.",
	'no-device': 'No microphone was found. Plug one in and try again.',
	failed: "Couldn't start recording. Try again."
};

/** 12_400 → "0:12", 75_000 → "1:15" */
export function formatElapsed(ms: number): string {
	const s = Math.max(0, Math.floor(ms / 1000));
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}

/** A recorded blob as a file the composer can attach, e.g. "voice-2026-11-24-1412.webm". */
export function voiceFile(blob: Blob, at: Date = new Date()): File {
	const t = blob.type || 'audio/webm';
	const ext = t.includes('mp4') ? 'm4a' : t.includes('ogg') ? 'ogg' : 'webm';
	const p = (n: number) => String(n).padStart(2, '0');
	const stamp = `${at.getFullYear()}-${p(at.getMonth() + 1)}-${p(at.getDate())}-${p(at.getHours())}${p(at.getMinutes())}${p(at.getSeconds())}`;
	return new File([blob], `voice-${stamp}.${ext}`, { type: t });
}

export interface RecorderOptions {
	env: RecorderEnv;
	maxMs?: number;
	onchange?: (s: RecorderSnapshot) => void;
	onrecorded?: (blob: Blob, durationMs: number) => void;
}

export class Recorder {
	private env: RecorderEnv;
	private maxMs: number;
	private onchange?: (s: RecorderSnapshot) => void;
	private onrecorded?: (blob: Blob, durationMs: number) => void;
	private snap: RecorderSnapshot = { state: 'idle', elapsedMs: 0 };
	private stream: MediaStream | null = null;
	private rec: MediaRecorderLike | null = null;
	private chunks: Blob[] = [];
	private startedAt = 0;
	private timer: unknown = null;
	/** bumped on cancel/dispose so a late getUserMedia or onstop is ignored */
	private gen = 0;
	private discard = false;

	constructor(o: RecorderOptions) {
		this.env = o.env;
		this.maxMs = o.maxMs ?? DEFAULT_MAX_MS;
		this.onchange = o.onchange;
		this.onrecorded = o.onrecorded;
		if (!isSupported(this.env)) this.snap = { state: 'error', elapsedMs: 0, error: 'unsupported' };
	}

	get snapshot(): RecorderSnapshot {
		return this.snap;
	}
	get supported(): boolean {
		return isSupported(this.env);
	}

	private now() {
		return (this.env.now ?? Date.now)();
	}
	private set(s: RecorderSnapshot) {
		this.snap = s;
		this.onchange?.(s);
	}

	/** Ask the browser up front (no prompt); a known "denied" shows the message before the first click. */
	async checkPermission(): Promise<void> {
		if (!this.supported || !this.env.permission) return;
		const p = await this.env.permission();
		if (p === 'denied' && this.snap.state === 'idle') this.set({ state: 'error', elapsedMs: 0, error: 'denied' });
	}

	async start(): Promise<void> {
		if (this.snap.state === 'requesting' || this.snap.state === 'recording' || this.snap.state === 'stopping') return;
		if (!this.supported) {
			this.set({ state: 'error', elapsedMs: 0, error: 'unsupported' });
			return;
		}
		const gen = ++this.gen;
		this.set({ state: 'requesting', elapsedMs: 0 });
		let stream: MediaStream;
		try {
			stream = await this.env.getUserMedia!({ audio: true });
		} catch (err) {
			if (gen !== this.gen) return;
			this.set({ state: 'error', elapsedMs: 0, error: classifyError(err) });
			return;
		}
		if (gen !== this.gen) {
			// cancelled while the permission prompt was up
			stopTracks(stream);
			return;
		}
		this.stream = stream;
		let rec: MediaRecorderLike;
		try {
			const MR = this.env.MediaRecorder!;
			const mimeType = pickMimeType(MR);
			rec = mimeType ? new MR(stream, { mimeType }) : new MR(stream);
		} catch {
			this.release();
			this.set({ state: 'error', elapsedMs: 0, error: 'failed' });
			return;
		}
		this.rec = rec;
		this.chunks = [];
		this.discard = false;
		rec.ondataavailable = (e) => {
			if (e.data && e.data.size > 0) this.chunks.push(e.data);
		};
		rec.onerror = () => {
			if (gen !== this.gen) return;
			this.discard = true;
			this.release();
			this.set({ state: 'error', elapsedMs: 0, error: 'failed' });
		};
		rec.onstop = () => this.finish(gen);
		try {
			rec.start(1000);
		} catch {
			this.release();
			this.set({ state: 'error', elapsedMs: 0, error: 'failed' });
			return;
		}
		this.startedAt = this.now();
		this.set({ state: 'recording', elapsedMs: 0 });
		const si = this.env.setInterval ?? ((fn: () => void, ms: number) => setInterval(fn, ms));
		this.timer = si(() => this.tick(), TICK_MS);
	}

	/** Called on each timer tick (exposed for tests with a manual clock). */
	tick(): void {
		if (this.snap.state !== 'recording') return;
		const elapsedMs = this.now() - this.startedAt;
		if (elapsedMs >= this.maxMs) {
			this.set({ state: 'recording', elapsedMs: this.maxMs });
			this.stop();
			return;
		}
		if (Math.floor(elapsedMs / 1000) !== Math.floor(this.snap.elapsedMs / 1000)) this.set({ state: 'recording', elapsedMs });
	}

	/** Finish and emit the recording. */
	stop(): void {
		if (this.snap.state !== 'recording' || !this.rec) return;
		const elapsedMs = Math.min(this.maxMs, this.now() - this.startedAt);
		this.clearTimer();
		this.set({ state: 'stopping', elapsedMs });
		try {
			if (this.rec.state !== 'inactive') this.rec.stop();
			else this.finish(this.gen);
		} catch {
			this.finish(this.gen);
		}
	}

	/** Throw the recording away (Escape). Also cancels a pending permission request. */
	cancel(): void {
		const s = this.snap.state;
		if (s !== 'requesting' && s !== 'recording' && s !== 'stopping') return;
		this.gen++;
		this.discard = true;
		this.clearTimer();
		try {
			if (this.rec && this.rec.state !== 'inactive') this.rec.stop();
		} catch {
			/* ignore */
		}
		this.release();
		this.set({ state: 'idle', elapsedMs: 0 });
	}

	/** Leave the error state (e.g. after the user changed the permission). */
	reset(): void {
		if (this.snap.state !== 'error') return;
		this.set(this.supported ? { state: 'idle', elapsedMs: 0 } : { state: 'error', elapsedMs: 0, error: 'unsupported' });
	}

	dispose(): void {
		this.gen++;
		this.discard = true;
		this.clearTimer();
		try {
			if (this.rec && this.rec.state !== 'inactive') this.rec.stop();
		} catch {
			/* ignore */
		}
		this.release();
		this.onchange = undefined;
		this.onrecorded = undefined;
	}

	private finish(gen: number) {
		if (gen !== this.gen || this.discard) return;
		const durationMs = this.snap.elapsedMs;
		const type = this.rec?.mimeType || this.chunks[0]?.type || 'audio/webm';
		const blob = new Blob(this.chunks, { type });
		this.release();
		this.set({ state: 'idle', elapsedMs: 0 });
		if (blob.size > 0) this.onrecorded?.(blob, durationMs);
	}

	private clearTimer() {
		if (this.timer == null) return;
		const ci = this.env.clearInterval ?? ((id: unknown) => clearInterval(id as ReturnType<typeof setInterval>));
		ci(this.timer);
		this.timer = null;
	}

	private release() {
		if (this.stream) stopTracks(this.stream);
		this.stream = null;
		this.rec = null;
		this.chunks = [];
	}
}

function stopTracks(s: MediaStream) {
	try {
		for (const t of s.getTracks()) t.stop();
	} catch {
		/* ignore */
	}
}
