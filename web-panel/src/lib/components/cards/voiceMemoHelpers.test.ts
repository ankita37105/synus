import { describe, expect, it } from 'vitest';
import {
	VOICE_MARKER,
	audioMimeOf,
	bucketPeaks,
	cachePeaks,
	cachedPeaks,
	formatClock,
	formatMemoText,
	isAudioName,
	nextSpeed,
	parseVoiceMemo,
	speedLabel
} from './voiceMemo';

const audio = { name: 'voice-2026-12-01-1412.webm', id: 'f1' };

describe('audio detection', () => {
	it('knows the audio types by extension', () => {
		expect(audioMimeOf('a.webm')).toBe('audio/webm');
		expect(audioMimeOf('a.OGG')).toBe('audio/ogg');
		expect(audioMimeOf('a.m4a')).toBe('audio/mp4');
		expect(audioMimeOf('a.mp3')).toBe('audio/mpeg');
		expect(audioMimeOf('a.wav')).toBe('audio/wav');
		expect(isAudioName('notes.pdf')).toBe(false);
		expect(isAudioName('noext')).toBe(false);
	});
});

describe('memo text', () => {
	it('formats and parses back', () => {
		const text = formatMemoText('  hello there ');
		expect(text).toBe(`${VOICE_MARKER}\nhello there`);
		expect(parseVoiceMemo(text, [audio])).toEqual({ file: audio, transcript: 'hello there' });
	});
	it('keeps multi-line transcripts', () => {
		expect(parseVoiceMemo(formatMemoText('one\ntwo'), [audio])?.transcript).toBe('one\ntwo');
	});
	it('allows an empty transcript', () => {
		expect(parseVoiceMemo(formatMemoText(''), [audio])).toEqual({ file: audio, transcript: '' });
	});
	it('needs the marker first and an audio attachment', () => {
		expect(parseVoiceMemo('hello', [audio])).toBeNull();
		expect(parseVoiceMemo(`say this\n${VOICE_MARKER}\nhi`, [audio])).toBeNull();
		expect(parseVoiceMemo(formatMemoText('hi'), [])).toBeNull();
		expect(parseVoiceMemo(formatMemoText('hi'), [{ name: 'a.pdf', id: 'x' }])).toBeNull();
		expect(parseVoiceMemo(`${VOICE_MARKER}x`, [audio])).toBeNull();
	});
	it('picks the audio file among several', () => {
		const r = parseVoiceMemo(formatMemoText('hi'), [{ name: 'a.png', id: 'p' }, audio]);
		expect(r?.file.id).toBe('f1');
	});
});

describe('bucketPeaks', () => {
	it('returns the asked number of bars, scaled to 1', () => {
		const s = new Float32Array(480);
		s[5] = 0.25;
		s[250] = -0.5;
		const p = bucketPeaks(s, 48);
		expect(p).toHaveLength(48);
		expect(Math.max(...p)).toBe(1);
		expect(p[25]).toBe(1);
		expect(p[0]).toBeCloseTo(0.5);
		expect(p[10]).toBeLessThan(0.1);
	});
	it('draws flat small bars for silence and empty input', () => {
		expect(new Set(bucketPeaks(new Float32Array(100), 8)).size).toBe(1);
		expect(bucketPeaks([], 4)).toHaveLength(4);
		expect(Math.min(...bucketPeaks([], 4))).toBeGreaterThan(0);
	});
	it('handles fewer samples than bars', () => {
		const p = bucketPeaks([0.5, 1], 6);
		expect(p).toHaveLength(6);
		expect(Math.max(...p)).toBe(1);
	});
});

describe('clock and speed', () => {
	it('formats time', () => {
		expect(formatClock(138.9)).toBe('2:18');
		expect(formatClock(5)).toBe('0:05');
		expect(formatClock(NaN)).toBe('0:00');
		expect(formatClock(Infinity)).toBe('0:00');
	});
	it('cycles speeds', () => {
		expect(nextSpeed(1)).toBe(1.5);
		expect(nextSpeed(1.5)).toBe(2);
		expect(nextSpeed(2)).toBe(1);
		expect(speedLabel(1.5)).toBe('1.5×');
	});
});

describe('peak cache', () => {
	it('returns what was stored', () => {
		expect(cachedPeaks('zz')).toBeUndefined();
		cachePeaks('zz', [1, 2]);
		expect(cachedPeaks('zz')).toEqual([1, 2]);
	});
});
