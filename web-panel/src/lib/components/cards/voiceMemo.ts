// Pure helpers for voice memos: the message line format, detection, waveform bucketing, times.
//
// A voice memo is an ordinary user message: the text carries MARKER and the transcript (so bots
// read it), and the uploaded recording rides along as the usual "[Attached file: ...]" line.
//   [Voice memo transcript]
//   <what was said>
//
//   [Attached file: voice-2026-12-01-1412.webm (file_id: abc)]

export const VOICE_MARKER = '[Voice memo transcript]';
export const WAVE_BARS = 48;
export const SPEEDS = [1, 1.5, 2] as const;
export type Speed = (typeof SPEEDS)[number];

const AUDIO_EXT: Record<string, string> = {
	webm: 'audio/webm',
	ogg: 'audio/ogg',
	oga: 'audio/ogg',
	opus: 'audio/ogg',
	m4a: 'audio/mp4',
	mp3: 'audio/mpeg',
	wav: 'audio/wav'
};

/** The audio mime for a file name (by extension), or '' when it is not one of the audio types we play. */
export function audioMimeOf(name: string): string {
	const i = name.lastIndexOf('.');
	if (i < 0) return '';
	return AUDIO_EXT[name.slice(i + 1).toLowerCase()] ?? '';
}
export const isAudioName = (name: string): boolean => audioMimeOf(name) !== '';

/** The message text for a memo: marker line, then the transcript (may be empty). */
export function formatMemoText(transcript: string): string {
	const t = transcript.trim();
	return t ? `${VOICE_MARKER}\n${t}` : VOICE_MARKER;
}

export interface VoiceMemoParts {
	file: { name: string; id: string };
	transcript: string;
}

/**
 * Is this user message a voice memo? `text` is the message without its attachment lines, `files` the
 * attachments. Needs the marker as the first line and at least one audio attachment.
 */
export function parseVoiceMemo(text: string, files: { name: string; id: string }[]): VoiceMemoParts | null {
	const t = text.trim();
	if (!t.startsWith(VOICE_MARKER)) return null;
	const rest = t.slice(VOICE_MARKER.length);
	if (rest && !/^\r?\n/.test(rest) && !/^\s/.test(rest)) return null; // "[Voice memo transcript]x" is not ours
	const file = files.find((f) => isAudioName(f.name));
	if (!file) return null;
	return { file, transcript: rest.trim() };
}

/**
 * Reduce decoded samples to `bars` heights in 0..1 (peak per bucket, scaled so the loudest bar is 1).
 * Silence gives small flat bars so the waveform still draws.
 */
export function bucketPeaks(samples: ArrayLike<number>, bars: number = WAVE_BARS): number[] {
	const n = Math.max(1, Math.floor(bars));
	const out = new Array<number>(n).fill(0);
	const len = samples.length;
	if (len === 0) return out.map(() => MIN_BAR);
	for (let b = 0; b < n; b++) {
		const from = Math.floor((b * len) / n);
		const to = Math.max(from + 1, Math.floor(((b + 1) * len) / n));
		let peak = 0;
		for (let i = from; i < to && i < len; i++) {
			const v = Math.abs(samples[i] as number);
			if (v > peak) peak = v;
		}
		out[b] = peak;
	}
	const max = Math.max(...out);
	if (max <= 1e-4) return out.map(() => MIN_BAR);
	return out.map((v) => Math.max(MIN_BAR, v / max));
}
const MIN_BAR = 0.08;

/** 138 → "2:18", 5.4 → "0:05"; NaN/Infinity → "0:00" */
export function formatClock(seconds: number): string {
	const s = Number.isFinite(seconds) ? Math.max(0, Math.floor(seconds)) : 0;
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}

/** The next speed in 1 → 1.5 → 2 → 1. */
export function nextSpeed(s: number): Speed {
	const i = SPEEDS.indexOf(s as Speed);
	return SPEEDS[(i + 1) % SPEEDS.length]!;
}
/** "1×", "1.5×", "2×" */
export const speedLabel = (s: number): string => `${s}×`;

// ---- waveform cache (per file id, so scrolling a long chat does not decode twice) ----
const cache = new Map<string, number[]>();
export const cachedPeaks = (id: string): number[] | undefined => cache.get(id);
export function cachePeaks(id: string, peaks: number[]) {
	if (cache.size >= 200) cache.delete(cache.keys().next().value as string);
	cache.set(id, peaks);
}

/** Decode a recording with Web Audio and bucket it; null when the browser cannot decode it. */
export async function decodePeaks(blob: Blob, bars: number = WAVE_BARS): Promise<{ peaks: number[]; duration: number } | null> {
	const Ctx = (globalThis as { AudioContext?: typeof AudioContext; webkitAudioContext?: typeof AudioContext }).AudioContext ??
		(globalThis as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
	if (!Ctx) return null;
	let ctx: AudioContext | null = null;
	try {
		ctx = new Ctx();
		const buf = await ctx.decodeAudioData(await blob.arrayBuffer());
		return { peaks: bucketPeaks(buf.getChannelData(0), bars), duration: buf.duration };
	} catch {
		return null;
	} finally {
		void ctx?.close().catch(() => {});
	}
}
