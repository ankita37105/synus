// Voice call mode, without the UI: a pure state machine plus the helpers the loop needs
// (voice-activity detection, reply picking, markdown to speakable text). CallWidget.svelte wires
// them to the recorder, api.transcribe, the chat send path and speechSynthesis.

import type { Message } from '$lib/api/types';

// ---- state machine ----------------------------------------------------------

export type CallPhase = 'starting' | 'listening' | 'transcribing' | 'thinking' | 'speaking' | 'ended';
export type CallProblem = 'no-mic' | 'denied' | 'no-transcribe' | 'failed';

export interface CallState {
	phase: CallPhase;
	muted: boolean;
	/** set when the call ended (or cannot go on) because of a problem */
	problem?: CallProblem;
	/** speech output is missing: replies stay in the chat as text */
	silentReplies: boolean;
}

export type CallEvent =
	| { type: 'ready' } // mic open, start listening
	| { type: 'turn' } // a spoken turn was recorded
	| { type: 'heard'; text: string } // transcription came back ('' = nothing understood)
	| { type: 'reply'; text: string } // the bot answered ('' = nothing to say aloud)
	| { type: 'spoken' } // speech finished
	| { type: 'interrupt' } // the user started talking over the bot
	| { type: 'mute'; on: boolean }
	| { type: 'problem'; problem: CallProblem }
	| { type: 'no-speech-output' }
	| { type: 'end' };

export function initialCall(): CallState {
	return { phase: 'starting', muted: false, silentReplies: false };
}

export function reduceCall(s: CallState, e: CallEvent): CallState {
	if (s.phase === 'ended') return s;
	switch (e.type) {
		case 'ready':
			return s.phase === 'starting' ? { ...s, phase: 'listening' } : s;
		case 'turn':
			return s.phase === 'listening' ? { ...s, phase: 'transcribing' } : s;
		case 'heard':
			if (s.phase !== 'transcribing') return s;
			return { ...s, phase: e.text.trim() ? 'thinking' : 'listening' };
		case 'reply':
			if (s.phase !== 'thinking') return s;
			if (!e.text.trim() || s.silentReplies) return { ...s, phase: 'listening' };
			return { ...s, phase: 'speaking' };
		case 'spoken':
			return s.phase === 'speaking' ? { ...s, phase: 'listening' } : s;
		case 'interrupt':
			return s.phase === 'speaking' ? { ...s, phase: 'listening' } : s;
		case 'mute':
			return { ...s, muted: e.on };
		case 'no-speech-output':
			return { ...s, silentReplies: true };
		case 'problem':
			return { ...s, phase: 'ended', problem: e.problem };
		case 'end':
			return { ...s, phase: 'ended' };
	}
}

export function statusText(s: CallState): string {
	if (s.phase === 'ended') return s.problem ? PROBLEM_TEXT[s.problem] : 'Call ended';
	if (s.phase === 'starting') return 'Connecting…';
	if (s.muted && s.phase === 'listening') return 'Muted';
	switch (s.phase) {
		case 'listening':
			return 'Listening…';
		case 'transcribing':
		case 'thinking':
			return 'Thinking…';
		case 'speaking':
			return 'Speaking…';
	}
}

export const PROBLEM_TEXT: Record<CallProblem, string> = {
	'no-mic': "Voice chat needs a microphone, and this browser can't provide one.",
	denied: "Microphone access is blocked. Allow it in your browser's site settings, then start again.",
	'no-transcribe': "Voice chat isn't available: this server can't turn speech into text yet.",
	failed: "The call stopped because something went wrong. Try again."
};

/** The hub answering 404/501 means it has no speech-to-text. */
export function isTranscribeMissing(e: unknown): boolean {
	const status = (e as { status?: number } | null)?.status;
	return status === 404 || status === 501;
}

// ---- voice activity detection ----------------------------------------------

export interface VadOptions {
	/** RMS (0..1) above which a frame counts as speech */
	threshold: number;
	/** silence after speech that ends a turn */
	silenceMs: number;
	/** speech must last this long before it counts (ignores clicks and coughs) */
	minSpeechMs: number;
}

export const LISTEN_VAD: VadOptions = { threshold: 0.03, silenceMs: 1200, minSpeechMs: 250 };
/** while the bot talks, its own voice leaks into the mic: ask for louder, longer speech */
export const INTERRUPT_VAD: VadOptions = { threshold: 0.09, silenceMs: 1200, minSpeechMs: 350 };

/** RMS of a time-domain frame: Float32 (-1..1) or Uint8 (128 = silence, from getByteTimeDomainData). */
export function rmsOf(frame: Float32Array | Uint8Array): number {
	if (frame.length === 0) return 0;
	let sum = 0;
	if (frame instanceof Uint8Array) {
		for (let i = 0; i < frame.length; i++) {
			const v = (frame[i]! - 128) / 128;
			sum += v * v;
		}
	} else {
		for (let i = 0; i < frame.length; i++) sum += frame[i]! * frame[i]!;
	}
	return Math.sqrt(sum / frame.length);
}

export type VadEvent = 'speech-start' | 'speech-end' | null;

/** Feed one level reading at a time; it says when a turn of speech starts and when it is over. */
export class Vad {
	private o: VadOptions;
	private loudSince: number | null = null;
	private lastLoud = 0;
	private speaking = false;

	constructor(o: VadOptions = LISTEN_VAD) {
		this.o = o;
	}

	get inSpeech(): boolean {
		return this.speaking;
	}

	reset(o?: VadOptions): void {
		if (o) this.o = o;
		this.loudSince = null;
		this.lastLoud = 0;
		this.speaking = false;
	}

	push(rms: number, nowMs: number): VadEvent {
		const loud = rms >= this.o.threshold;
		if (loud) {
			this.lastLoud = nowMs;
			if (this.loudSince == null) this.loudSince = nowMs;
			if (!this.speaking && nowMs - this.loudSince >= this.o.minSpeechMs) {
				this.speaking = true;
				return 'speech-start';
			}
			return null;
		}
		if (!this.speaking) {
			// a short blip that never became speech
			if (this.loudSince != null && nowMs - this.lastLoud > 200) this.loudSince = null;
			return null;
		}
		if (nowMs - this.lastLoud >= this.o.silenceMs) {
			this.speaking = false;
			this.loudSince = null;
			return 'speech-end';
		}
		return null;
	}
}

// ---- the bot's reply --------------------------------------------------------

/** The newest assistant message that was not there when the turn was sent. */
export function pickReply(messages: readonly Message[], seenIds: ReadonlySet<string>): Message | null {
	for (let i = messages.length - 1; i >= 0; i--) {
		const m = messages[i]!;
		if (m.role === 'assistant' && !seenIds.has(m.id) && m.content.trim()) return m;
		if (m.role === 'user' && !seenIds.has(m.id)) return null; // only our own message so far
	}
	return null;
}

export const CODE_NOTE = "I've put the code in the chat.";

/** Markdown to something worth reading aloud. Long code blocks become a short note. */
export function speakable(md: string, maxCodeChars = 160): string {
	let sawLongCode = false;
	let t = md.replace(/```[^\n]*\n?([\s\S]*?)(```|$)/g, (_m, code: string) => {
		if (code.trim().length > maxCodeChars) {
			sawLongCode = true;
			return '\n';
		}
		return `\n${code.trim()}\n`;
	});
	t = t
		.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1') // images: alt text
		.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1') // links: the label
		.replace(/<[^>\n]+>/g, '') // html tags
		.replace(/^\s{0,3}#{1,6}\s+/gm, '')
		.replace(/^\s{0,3}>\s?/gm, '')
		.replace(/^\s*[-*+]\s+/gm, '')
		.replace(/^\s*\d+[.)]\s+/gm, '')
		.replace(/^\s*([-*_]\s*){3,}$/gm, '')
		.replace(/\|/g, ' ')
		.replace(/(\*\*|__|~~)/g, '')
		.replace(/(?<![\w*])[*_]([^*_\n]+)[*_](?![\w*])/g, '$1')
		.replace(/`([^`]+)`/g, '$1')
		.replace(/https?:\/\/\S+/g, 'a link')
		.replace(/[ \t]+/g, ' ')
		.replace(/\n{2,}/g, '. ')
		.replace(/\s*\n\s*/g, ' ')
		.replace(/([:;,.])\s*\.(\s|$)/g, '$1$2')
		.trim();
	if (sawLongCode) t = t ? `${t} ${CODE_NOTE}` : CODE_NOTE;
	return t;
}

/** Split into chunks speechSynthesis copes with (long utterances get cut off in some browsers). */
export function speechChunks(text: string, max = 200): string[] {
	const out: string[] = [];
	const sentences = text.match(/[^.!?。！？]+[.!?。！？]*\s*/g) ?? [text];
	let cur = '';
	for (const s of sentences) {
		if (cur && cur.length + s.length > max) {
			out.push(cur.trim());
			cur = '';
		}
		if (s.length > max) {
			for (let i = 0; i < s.length; i += max) out.push(s.slice(i, i + max).trim());
		} else cur += s;
	}
	if (cur.trim()) out.push(cur.trim());
	return out.filter(Boolean);
}

/** The language to speak and listen in: the browser's, falling back to English. */
export function speechLang(nav?: { language?: string; languages?: readonly string[] }): string {
	const l = nav?.language || nav?.languages?.[0];
	return l && /^[a-z]{2,3}(-[A-Za-z0-9]+)*$/i.test(l) ? l : 'en-US';
}

/** The best installed voice for a language tag (exact, then same base language). */
export function pickVoice<V extends { lang: string; default?: boolean }>(voices: readonly V[], lang: string): V | null {
	const l = lang.toLowerCase();
	const base = l.split('-')[0]!;
	const norm = (v: V) => v.lang.toLowerCase().replace('_', '-');
	return (
		voices.find((v) => norm(v) === l) ??
		voices.find((v) => norm(v).split('-')[0] === base && v.default) ??
		voices.find((v) => norm(v).split('-')[0] === base) ??
		null
	);
}

export interface TranscriptLine {
	who: 'you' | 'bot';
	text: string;
}

/** Keep the live transcript short: the last few lines. */
export function pushLine(lines: readonly TranscriptLine[], line: TranscriptLine, keep = 4): TranscriptLine[] {
	return [...lines, line].slice(-keep);
}
