// CallWidget rendered: status text per phase, aria-live status, mute, end call, problems, a full turn
// with fake recorder / transcribe / speechSynthesis.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import CallWidget from './CallWidget.svelte';
import type { RecorderEnv } from '$lib/components/composer/recorder';
import type { Message } from '$lib/api/types';

beforeEach(() => {
	// jsdom has no SpeechSynthesisUtterance
	vi.stubGlobal(
		'SpeechSynthesisUtterance',
		class {
			text: string;
			lang = '';
			voice: unknown = null;
			onend: ((e: unknown) => void) | null = null;
			onerror: ((e: { error: string }) => void) | null = null;
			constructor(t: string) {
				this.text = t;
			}
		}
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
	cleanup();
	vi.restoreAllMocks();
});

function fakeEnv(opts: { reject?: unknown } = {}) {
	const track = { enabled: true, stop: vi.fn() };
	const stream = { getTracks: () => [track], getAudioTracks: () => [track] } as unknown as MediaStream;
	class FakeMR {
		state: 'inactive' | 'recording' | 'paused' = 'inactive';
		mimeType = 'audio/webm';
		ondataavailable: ((e: { data: Blob }) => void) | null = null;
		onstop: (() => void) | null = null;
		onerror: ((e: unknown) => void) | null = null;
		start() {
			this.state = 'recording';
		}
		stop() {
			this.state = 'inactive';
			this.ondataavailable?.({ data: new Blob(['abc'], { type: 'audio/webm' }) });
			this.onstop?.();
		}
	}
	const env: RecorderEnv = {
		getUserMedia: vi.fn(async () => {
			if (opts.reject) throw opts.reject;
			return stream;
		}),
		MediaRecorder: FakeMR as unknown as RecorderEnv['MediaRecorder']
	};
	return { env, track };
}

function fakeSynth() {
	const spoken: SpeechSynthesisUtterance[] = [];
	const synth = {
		getVoices: () => [],
		cancel: vi.fn(),
		speak: vi.fn((u: SpeechSynthesisUtterance) => spoken.push(u))
	} as unknown as SpeechSynthesis;
	return { synth, spoken };
}

const look = { shape: 'orb', color: 3 } as const;
const msg = (id: string, role: 'user' | 'assistant', content: string) => ({ id, role, content }) as unknown as Message;

function mountWidget(over: Record<string, unknown> = {}) {
	const f = fakeEnv();
	const s = fakeSynth();
	const props = {
		botName: 'Nova',
		look,
		messages: [] as Message[],
		running: false,
		send: vi.fn(async () => true),
		onend: vi.fn(),
		transcribe: vi.fn(async () => 'hello there'),
		micEnv: f.env,
		synth: s.synth,
		...over
	};
	const r = render(CallWidget, props as any);
	return { ...r, props, ...f, ...s };
}
const phase = () => screen.getByTestId('call-widget').dataset.phase;
const waitPhase = (p: string) => waitFor(() => expect(phase()).toBe(p));
const status = () => screen.getByTestId('call-status').textContent;

describe('CallWidget', () => {
	it('is a labelled region whose status is a polite live region, and starts listening', async () => {
		mountWidget();
		const w = screen.getByTestId('call-widget');
		expect(w.getAttribute('aria-label')).toBe('Voice chat with Nova');
		const el = screen.getByTestId('call-status');
		expect(el.getAttribute('role')).toBe('status');
		expect(el.getAttribute('aria-live')).toBe('polite');
		expect(status()).toBe('Connecting…');
		await waitPhase('listening');
		expect(status()).toBe('Listening…');
		expect(screen.getByTestId('call-avatar').getAttribute('aria-label')).toBe('Tap when you are done talking');
	});

	it('mutes and unmutes, with the pressed state and status text following', async () => {
		const { track } = mountWidget();
		await waitPhase('listening');
		const mute = screen.getByTestId('call-mute');
		expect(mute.getAttribute('aria-label')).toBe('Mute microphone');
		expect(mute.getAttribute('aria-pressed')).toBe('false');
		await fireEvent.click(mute);
		expect(mute.getAttribute('aria-label')).toBe('Mute microphone');
		expect(mute.getAttribute('aria-pressed')).toBe('true');
		expect(status()).toBe('Muted');
		expect(track.enabled).toBe(false);
		await fireEvent.click(mute);
		expect(status()).toBe('Listening…');
		expect(track.enabled).toBe(true);
	});

	it('ends the call from the button and from Escape, stopping the mic', async () => {
		const a = mountWidget();
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-end'));
		expect(a.props.onend).toHaveBeenCalledOnce();
		expect(phase()).toBe('ended');
		expect(status()).toBe('Call ended');
		expect(a.track.stop).toHaveBeenCalled();
		expect(a.synth!.cancel).toHaveBeenCalled();
		cleanup();

		const b = mountWidget();
		await waitPhase('listening');
		await fireEvent.keyDown(screen.getByTestId('call-widget'), { key: 'Escape' });
		expect(b.props.onend).toHaveBeenCalledOnce();
	});

	it('releases a mic that arrives after the call ended and never starts listening', async () => {
		const f = fakeEnv();
		let resolve!: (s: MediaStream) => void;
		const stream = await f.env.getUserMedia!({ audio: true });
		(f.env.getUserMedia as ReturnType<typeof vi.fn>).mockImplementation(
			() => new Promise<MediaStream>((r) => (resolve = r))
		);
		const startSpy = vi.spyOn(f.env.MediaRecorder!.prototype as { start: () => void }, 'start');
		const AC = vi.fn();
		vi.stubGlobal('AudioContext', AC);
		const props = { botName: 'Nova', look, messages: [], running: false, send: vi.fn(async () => true), onend: vi.fn(), micEnv: f.env, synth: fakeSynth().synth };
		render(CallWidget, props as any);
		await fireEvent.click(screen.getByTestId('call-end'));
		resolve(stream);
		await new Promise((r) => setTimeout(r, 20));
		expect(f.track.stop).toHaveBeenCalled();
		expect(AC).not.toHaveBeenCalled();
		expect(startSpy).not.toHaveBeenCalled();
		expect(phase()).toBe('ended');
	});

	it('sends what was said and shows it in the transcript while thinking', async () => {
		const m = mountWidget({ running: true });
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitFor(() => expect(m.props.send).toHaveBeenCalledWith('hello there'));
		expect(m.props.transcribe).toHaveBeenCalledOnce();
		await waitPhase('thinking');
		expect(status()).toBe('Thinking…');
		expect(screen.getByTestId('call-transcript').textContent).toContain('hello there');
	});

	it('reads the bot reply aloud and returns to listening when speech ends', async () => {
		let messages: Message[] = [msg('u0', 'user', 'old')];
		const m = mountWidget({ messages, running: true });
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitPhase('thinking');
		messages = [...messages, msg('u1', 'user', 'hello there'), msg('a1', 'assistant', 'Hi, **friend**.')];
		await m.rerender({ messages, running: false } as any);
		await waitPhase('speaking');
		expect(status()).toBe('Speaking…');
		expect(screen.getByTestId('call-avatar').getAttribute('aria-label')).toBe('Tap to interrupt');
		expect(m.spoken).toHaveLength(1);
		expect(m.spoken[0]!.text).toBe('Hi, friend.');
		m.spoken[0]!.onend?.(new Event('end') as SpeechSynthesisEvent);
		await waitPhase('listening');
		expect(screen.getByTestId('call-transcript').textContent).toContain('Hi, friend.');
	});

	it('tapping the avatar while the bot speaks interrupts it', async () => {
		const m = mountWidget({ running: true });
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitPhase('thinking');
		await m.rerender({
			messages: [msg('u1', 'user', 'hello there'), msg('a1', 'assistant', 'A long answer.')],
			running: false
		} as any);
		await waitPhase('speaking');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitPhase('listening');
		expect(m.synth!.cancel).toHaveBeenCalled();
	});

	it('goes back to listening when nothing was understood', async () => {
		const m = mountWidget({ transcribe: vi.fn(async () => '   ') });
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitFor(() => expect(m.props.transcribe).toHaveBeenCalled());
		await waitPhase('listening');
		expect(m.props.send).not.toHaveBeenCalled();
	});

	it('ends with an alert when the server has no speech to text (404)', async () => {
		const m = mountWidget({
			transcribe: vi.fn(async () => {
				throw Object.assign(new Error('nope'), { status: 404 });
			})
		});
		await waitPhase('listening');
		await fireEvent.click(screen.getByTestId('call-avatar'));
		await waitPhase('ended');
		const alert = screen.getByTestId('call-problem');
		expect(alert.getAttribute('role')).toBe('alert');
		expect(alert.textContent).toMatch(/speech into text/);
		expect(screen.queryByTestId('call-mute')).toBeNull();
		expect(screen.getByTestId('call-end').getAttribute('aria-label')).toBe('Close');
		await fireEvent.click(screen.getByTestId('call-end'));
		expect(m.props.onend).toHaveBeenCalled();
	});

	it('says so when the microphone is blocked', async () => {
		const f = fakeEnv({ reject: Object.assign(new Error('x'), { name: 'NotAllowedError' }) });
		mountWidget({ micEnv: f.env });
		await waitPhase('ended');
		expect(screen.getByTestId('call-problem').textContent).toMatch(/blocked/);
	});

	it('says so when there is no microphone support', async () => {
		mountWidget({ micEnv: {} });
		await waitPhase('ended');
		expect(screen.getByTestId('call-problem').textContent).toMatch(/needs a microphone/);
	});

	it('notes that replies stay in the chat when speech output is missing', async () => {
		mountWidget({ synth: null });
		await waitFor(() => expect(screen.getByTestId('call-silent')).toBeTruthy());
	});

	it('Open chat toggles the compact view and calls onopenchat only when opening', async () => {
		const onopenchat = vi.fn();
		mountWidget({ onopenchat, synth: null });
		await waitPhase('listening');
		const chat = screen.getByTestId('call-chat');
		expect(chat.getAttribute('aria-label')).toBe('Open chat');
		await fireEvent.click(chat);
		expect(onopenchat).toHaveBeenCalledOnce();
		expect(chat.getAttribute('aria-label')).toBe('Open chat');
		expect(chat.getAttribute('aria-pressed')).toBe('true');
		expect(screen.queryByTestId('call-silent')).toBeNull();
		await fireEvent.click(chat);
		expect(onopenchat).toHaveBeenCalledOnce();
	});
});
