import { describe, expect, it } from 'vitest';
import type { Message } from '$lib/api/types';
import {
	CODE_NOTE,
	INTERRUPT_VAD,
	Vad,
	initialCall,
	isTranscribeMissing,
	pickReply,
	pickVoice,
	pushLine,
	reduceCall,
	rmsOf,
	speakable,
	speechChunks,
	speechLang,
	statusText,
	type CallEvent,
	type CallState
} from './callLoop';

const run = (events: CallEvent[], from: CallState = initialCall()) => events.reduce(reduceCall, from);
const msg = (id: string, role: Message['role'], content = 'x'): Message => ({ id, thread_id: 't', role, content, created_at: 0 });

describe('state machine', () => {
	it('walks one full turn and loops back to listening', () => {
		let s = run([{ type: 'ready' }]);
		expect(statusText(s)).toBe('Listening…');
		s = run([{ type: 'turn' }, { type: 'heard', text: 'hi' }], s);
		expect(s.phase).toBe('thinking');
		expect(statusText(s)).toBe('Thinking…');
		s = run([{ type: 'reply', text: 'hello' }], s);
		expect(statusText(s)).toBe('Speaking…');
		s = run([{ type: 'spoken' }], s);
		expect(s.phase).toBe('listening');
	});
	it('goes back to listening when nothing was understood', () => {
		const s = run([{ type: 'ready' }, { type: 'turn' }, { type: 'heard', text: '  ' }]);
		expect(s.phase).toBe('listening');
	});
	it('interrupt only matters while speaking', () => {
		expect(run([{ type: 'ready' }, { type: 'interrupt' }]).phase).toBe('listening');
		const s = run([{ type: 'ready' }, { type: 'turn' }, { type: 'heard', text: 'a' }, { type: 'reply', text: 'b' }, { type: 'interrupt' }]);
		expect(s.phase).toBe('listening');
	});
	it('stays silent when speech output is missing', () => {
		const s = run([{ type: 'no-speech-output' }, { type: 'ready' }, { type: 'turn' }, { type: 'heard', text: 'a' }, { type: 'reply', text: 'b' }]);
		expect(s.phase).toBe('listening');
	});
	it('mute keeps the phase and shows Muted while listening', () => {
		const s = run([{ type: 'ready' }, { type: 'mute', on: true }]);
		expect(statusText(s)).toBe('Muted');
		expect(run([{ type: 'mute', on: false }], s).muted).toBe(false);
	});
	it('a problem ends the call and nothing revives it', () => {
		const s = run([{ type: 'ready' }, { type: 'problem', problem: 'denied' }, { type: 'ready' }, { type: 'turn' }]);
		expect(s.phase).toBe('ended');
		expect(statusText(s)).toMatch(/blocked/);
	});
	it('ignores out-of-order events', () => {
		expect(run([{ type: 'heard', text: 'x' }]).phase).toBe('starting');
		expect(run([{ type: 'ready' }, { type: 'reply', text: 'x' }]).phase).toBe('listening');
	});
	it('recognises a hub without transcribe', () => {
		expect(isTranscribeMissing({ status: 501 })).toBe(true);
		expect(isTranscribeMissing({ status: 400 })).toBe(false);
		expect(isTranscribeMissing(null)).toBe(false);
	});
});

describe('Vad', () => {
	const quiet = 0.005;
	const loud = 0.2;
	it('ends a turn after 1.2 s of silence following speech', () => {
		const v = new Vad();
		let t = 0;
		const ev: (string | null)[] = [];
		for (; t < 600; t += 50) ev.push(v.push(loud, t));
		expect(ev).toContain('speech-start');
		let end: string | null = null;
		for (; t < 600 + 1150; t += 50) end = v.push(quiet, t) ?? end;
		expect(end).toBeNull();
		for (; t < 600 + 1400; t += 50) end = v.push(quiet, t) ?? end;
		expect(end).toBe('speech-end');
	});
	it('ignores a short blip', () => {
		const v = new Vad();
		expect(v.push(loud, 0)).toBeNull();
		expect(v.push(loud, 100)).toBeNull();
		for (let t = 150; t < 3000; t += 50) expect(v.push(quiet, t)).toBeNull();
		expect(v.inSpeech).toBe(false);
	});
	it('never ends a turn that did not start', () => {
		const v = new Vad();
		for (let t = 0; t < 5000; t += 50) expect(v.push(quiet, t)).toBeNull();
	});
	it('a pause shorter than the silence window keeps the turn going', () => {
		const v = new Vad();
		let t = 0;
		for (; t < 500; t += 50) v.push(loud, t);
		for (; t < 1200; t += 50) expect(v.push(quiet, t)).toBeNull();
		for (; t < 1800; t += 50) v.push(loud, t);
		expect(v.inSpeech).toBe(true);
	});
	it('interrupt options need louder speech', () => {
		const v = new Vad(INTERRUPT_VAD);
		let started = false;
		for (let t = 0; t < 1000; t += 50) started ||= v.push(0.05, t) === 'speech-start';
		expect(started).toBe(false);
		for (let t = 1000; t < 1500; t += 50) started ||= v.push(0.2, t) === 'speech-start';
		expect(started).toBe(true);
	});
	it('reset clears a turn in progress', () => {
		const v = new Vad();
		for (let t = 0; t < 500; t += 50) v.push(loud, t);
		expect(v.inSpeech).toBe(true);
		v.reset();
		expect(v.inSpeech).toBe(false);
	});
});

describe('rmsOf', () => {
	it('is 0 for silence in both formats', () => {
		expect(rmsOf(new Uint8Array(64).fill(128))).toBe(0);
		expect(rmsOf(new Float32Array(64))).toBe(0);
		expect(rmsOf(new Float32Array(0))).toBe(0);
	});
	it('measures a full-scale square wave as 1', () => {
		expect(rmsOf(Float32Array.from([1, -1, 1, -1]))).toBeCloseTo(1);
		expect(rmsOf(Uint8Array.from([255, 1, 255, 1]))).toBeGreaterThan(0.95);
	});
});

describe('pickReply', () => {
	it('returns the new assistant message', () => {
		const seen = new Set(['a', 'u0']);
		const list = [msg('u0', 'user'), msg('a', 'assistant'), msg('u1', 'user'), msg('b', 'assistant', 'answer')];
		expect(pickReply(list, seen)?.id).toBe('b');
	});
	it('returns null while only our message is there', () => {
		expect(pickReply([msg('a', 'assistant'), msg('u1', 'user')], new Set(['a']))).toBeNull();
	});
	it('skips empty and system messages', () => {
		expect(pickReply([msg('b', 'assistant', '  '), msg('s', 'system')], new Set())).toBeNull();
	});
});

describe('speakable', () => {
	it('strips markdown', () => {
		const t = speakable('# Title\n\nSome **bold** and _soft_ text with [a link](https://x.io) and `code`.\n\n- one\n- two');
		expect(t).toBe('Title. Some bold and soft text with a link and code. one two');
	});
	it('replaces long code blocks with a note and keeps short ones', () => {
		const long = '```ts\n' + 'const a = 1;\n'.repeat(30) + '```';
		expect(speakable(`Here you go.\n\n${long}`)).toBe(`Here you go. ${CODE_NOTE}`);
		expect(speakable('Run:\n```\nls -la\n```')).toBe('Run: ls -la');
	});
	it('speaks bare urls as "a link"', () => {
		expect(speakable('see https://example.com/a/b?c=1 now')).toBe('see a link now');
	});
	it('an only-code reply becomes just the note', () => {
		expect(speakable('```\n' + 'x'.repeat(400) + '\n```')).toBe(CODE_NOTE);
	});
});

describe('speech helpers', () => {
	it('chunks long text on sentence ends', () => {
		const s = 'One two three. '.repeat(40);
		const parts = speechChunks(s, 100);
		expect(parts.length).toBeGreaterThan(3);
		expect(parts.every((p) => p.length <= 100)).toBe(true);
		expect(speechChunks('Hi there.')).toEqual(['Hi there.']);
	});
	it('picks the user language', () => {
		expect(speechLang({ language: 'de-DE' })).toBe('de-DE');
		expect(speechLang({ language: '' })).toBe('en-US');
		expect(speechLang(undefined)).toBe('en-US');
	});
	it('picks a voice by language', () => {
		const voices = [{ lang: 'en_US' }, { lang: 'de-AT' }, { lang: 'de-DE' }];
		expect(pickVoice(voices, 'de-DE')?.lang).toBe('de-DE');
		expect(pickVoice(voices, 'de-CH')?.lang).toBe('de-AT');
		expect(pickVoice(voices, 'en-US')?.lang).toBe('en_US');
		expect(pickVoice(voices, 'fr-FR')).toBeNull();
	});
	it('keeps the last transcript lines', () => {
		let l = pushLine([], { who: 'you', text: '1' }, 2);
		l = pushLine(l, { who: 'bot', text: '2' }, 2);
		l = pushLine(l, { who: 'you', text: '3' }, 2);
		expect(l.map((x) => x.text)).toEqual(['2', '3']);
	});
});
