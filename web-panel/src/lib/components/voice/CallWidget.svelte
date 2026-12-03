<script lang="ts">
	// Voice call with a bot: listen (recorder + silence detection), transcribe, send into the chat,
	// wait for the reply, read it aloud, listen again. No backend changes. The logic that can be
	// tested without a browser lives in callLoop.ts.
	import { onMount, tick, untrack } from 'svelte';
	import { api } from '$lib/api';
	import type { Message } from '$lib/api/types';
	import type { BotLook } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import { Recorder, browserEnv, classifyError, isSupported, type RecorderEnv } from '$lib/components/composer/recorder';
	import { toast } from '$lib/state/toast.svelte';
	import {
		INTERRUPT_VAD,
		LISTEN_VAD,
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
		type CallPhase,
		type TranscriptLine
	} from './callLoop';

	interface Props {
		botName: string;
		look: BotLook;
		/** this chat's live messages */
		messages: readonly Message[];
		/** a task of this chat is working */
		running: boolean;
		/** send text into the chat the way the composer does; false when it was not accepted */
		send: (text: string) => Promise<boolean>;
		/** the call is over (user ended it, or it could not go on and the user closed the notice) */
		onend: () => void;
		/** "Open chat": bring the conversation into view */
		onopenchat?: () => void;
		/** speech to text; default api.transcribe */
		transcribe?: (audio: Blob) => Promise<string>;
		/** test seams */
		micEnv?: RecorderEnv;
		synth?: SpeechSynthesis | null;
	}
	let {
		botName,
		look,
		messages,
		running,
		send,
		onend,
		onopenchat,
		transcribe = (b: Blob) => api.transcribe(b),
		micEnv,
		synth = typeof speechSynthesis !== 'undefined' ? speechSynthesis : null
	}: Props = $props();

	const lang = speechLang(typeof navigator !== 'undefined' ? navigator : undefined);

	let call = $state(initialCall());
	let lines = $state<TranscriptLine[]>([]);
	/** smoothed mic level 0..1, drives the pulse */
	let level = $state(0);
	let compact = $state(false);
	let root = $state<HTMLElement>();

	/** the phase right now (reads through a function so checks after an await are not narrowed) */
	const ph = (): CallPhase => call.phase;

	function dispatch(e: CallEvent) {
		call = reduceCall(call, e);
	}

	const phase = $derived(call.phase);
	const status = $derived(statusText(call));
	const active = $derived(!call.muted && (phase === 'listening' || phase === 'speaking'));
	const talking = $derived(phase === 'listening' && level > 0.04);

	// ---- microphone: one stream for the level meter and silence detection ----
	let stream: MediaStream | null = null;
	let ctx: AudioContext | null = null;
	let analyser: AnalyserNode | null = null;
	let frame: Uint8Array<ArrayBuffer> | null = null;
	let meterTimer: ReturnType<typeof setInterval> | null = null;
	const listenVad = new Vad(LISTEN_VAD);
	const talkOverVad = new Vad(INTERRUPT_VAD);

	/** set once the call is shut down or the component is destroyed: late async results are dropped */
	let down = false;
	// svelte-ignore state_referenced_locally -- the mic env is fixed for the life of a call (tests inject one)
	const env = micEnv ?? browserEnv();
	const recorder = new Recorder({
		env,
		onchange: (s) => {
			if (s.state === 'error' && s.error && phase !== 'ended') {
				dispatch({ type: 'problem', problem: s.error === 'denied' ? 'denied' : s.error === 'failed' ? 'failed' : 'no-mic' });
				shutdown();
			}
		},
		onrecorded: (blob) => void onTurn(blob)
	});

	async function openMic(): Promise<boolean> {
		if (!isSupported(env)) {
			dispatch({ type: 'problem', problem: 'no-mic' });
			return false;
		}
		try {
			const s = await env.getUserMedia!({ audio: { echoCancellation: true, noiseSuppression: true } });
			if (down) {
				// the call ended while the permission prompt was open: release the mic at once
				for (const t of s.getTracks()) t.stop();
				return false;
			}
			stream = s;
		} catch (e) {
			if (down) return false;
			const c = classifyError(e);
			dispatch({ type: 'problem', problem: c === 'denied' ? 'denied' : c === 'no-device' ? 'no-mic' : 'failed' });
			return false;
		}
		try {
			const AC = (globalThis as { AudioContext?: typeof AudioContext }).AudioContext;
			if (AC) {
				ctx = new AC();
				analyser = ctx.createAnalyser();
				analyser.fftSize = 1024;
				ctx.createMediaStreamSource(stream).connect(analyser);
				frame = new Uint8Array(new ArrayBuffer(analyser.fftSize));
			}
		} catch {
			analyser = null;
		}
		if (!analyser) {
			// no Web Audio: silence detection is impossible, so the user taps the avatar to end each turn
			tapOnly = true;
		}
		meterTimer = setInterval(meter, 50);
		return true;
	}
	let tapOnly = $state(false);

	function meter() {
		let rms = 0;
		if (analyser && frame && !call.muted) {
			analyser.getByteTimeDomainData(frame);
			rms = rmsOf(frame);
		}
		level = level * 0.6 + Math.min(1, rms * 4) * 0.4;
		const now = performance.now();
		if (call.phase === 'listening' && !call.muted) {
			if (listenVad.push(rms, now) === 'speech-end') endTurn();
		} else if (call.phase === 'speaking' && !call.muted) {
			if (talkOverVad.push(rms, now) === 'speech-start') interrupt();
		}
	}

	function startListening() {
		listenVad.reset();
		talkOverVad.reset();
		if (ph() === 'ended' || call.muted) return;
		void recorder.start();
	}

	/** the turn is over (silence, or the user tapped): stop recording, which delivers the blob */
	function endTurn() {
		if (call.phase !== 'listening') return;
		if (recorder.snapshot.state === 'recording') recorder.stop();
	}

	function interrupt() {
		synth?.cancel();
		dispatch({ type: 'interrupt' });
		startListening();
	}

	// ---- one turn: transcribe, send, wait, speak ----
	let seenIds = new Set<string>();
	let awaiting = $state(false);

	async function onTurn(blob: Blob) {
		if (call.phase !== 'listening') return;
		dispatch({ type: 'turn' });
		let text = '';
		try {
			text = (await transcribe(blob)).trim();
		} catch (e) {
			if (ph() === 'ended') return;
			if (isTranscribeMissing(e)) {
				dispatch({ type: 'problem', problem: 'no-transcribe' });
				shutdown();
				return;
			}
			toast.err(e);
		}
		if (ph() === 'ended') return;
		dispatch({ type: 'heard', text });
		if (!text) {
			startListening();
			return;
		}
		lines = pushLine(lines, { who: 'you', text });
		seenIds = new Set(messages.map((m) => m.id));
		let ok = false;
		try {
			ok = await send(text);
		} catch {
			ok = false;
		}
		if (ph() === 'ended') return;
		if (!ok) {
			dispatch({ type: 'reply', text: '' });
			startListening();
			return;
		}
		// our own message is in the list now; anything newer from the bot is the answer
		for (const m of messages) if (m.role === 'user') seenIds.add(m.id);
		awaiting = true;
	}

	// the answer: once the chat's task is done, the newest new assistant message
	$effect(() => {
		const list = messages;
		const busy = running;
		if (!awaiting || call.phase !== 'thinking') return;
		if (busy) return;
		const reply = pickReply(list, seenIds);
		if (reply) {
			untrack(() => finishWith(reply.content));
			return;
		}
		// the task ended without an answer (stopped, failed): give the stream a moment, then listen again
		const t = setTimeout(() => untrack(() => finishWith('')), 2500);
		return () => clearTimeout(t);
	});

	function finishWith(content: string) {
		awaiting = false;
		const said = speakable(content);
		if (said) lines = pushLine(lines, { who: 'bot', text: said });
		dispatch({ type: 'reply', text: said });
		if (call.phase === 'speaking') speak(said);
		else startListening();
	}

	function readSpeakPref(): boolean {
		try {
			return localStorage.getItem('synus.voice.speak') !== '0';
		} catch {
			return true;
		}
	}
	let speakAloud = $state(readSpeakPref());
	function toggleSpeak(e: Event) {
		speakAloud = (e.currentTarget as HTMLInputElement).checked;
		try {
			localStorage.setItem('synus.voice.speak', speakAloud ? '1' : '0');
		} catch {
			/* storage blocked: the choice lasts for this call */
		}
		if (!speakAloud && call.phase === 'speaking') {
			synth?.cancel();
			dispatch({ type: 'spoken' });
			startListening();
		}
	}

	function speak(text: string) {
		if (!synth || !speakAloud) {
			if (!synth) dispatch({ type: 'no-speech-output' });
			dispatch({ type: 'spoken' });
			startListening();
			return;
		}
		talkOverVad.reset();
		const voice = pickVoice(synth.getVoices(), lang);
		const parts = speechChunks(text);
		let done = 0;
		const finish = () => {
			if (++done < parts.length || call.phase !== 'speaking') return;
			dispatch({ type: 'spoken' });
			startListening();
		};
		synth.cancel();
		for (const p of parts) {
			const u = new SpeechSynthesisUtterance(p);
			u.lang = lang;
			if (voice) u.voice = voice;
			u.onend = finish;
			// a cancelled utterance ends the call's speaking through interrupt(), not here
			u.onerror = (ev) => {
				if (ev.error === 'interrupted' || ev.error === 'canceled') return;
				finish();
			};
			synth.speak(u);
		}
	}

	// ---- controls ----
	function toggleMute() {
		const on = !call.muted;
		dispatch({ type: 'mute', on });
		for (const t of stream?.getAudioTracks() ?? []) t.enabled = !on;
		if (on) recorder.cancel();
		else if (call.phase === 'listening') startListening();
	}

	function tapAvatar() {
		if (call.phase === 'listening') endTurn();
		else if (call.phase === 'speaking') interrupt();
	}

	let closed = false;
	function shutdown() {
		down = true;
		if (meterTimer) clearInterval(meterTimer);
		meterTimer = null;
		recorder.dispose();
		synth?.cancel();
		for (const t of stream?.getTracks() ?? []) t.stop();
		stream = null;
		void ctx?.close().catch(() => {});
		ctx = null;
		analyser = null;
		awaiting = false;
		level = 0;
	}
	function hangUp() {
		if (call.phase !== 'ended' || !closed) {
			dispatch({ type: 'end' });
			shutdown();
		}
		closed = true;
		onend();
	}

	function openChat() {
		compact = !compact;
		if (compact) onopenchat?.();
	}

	function onkeydown(e: KeyboardEvent) {
		// Escape inside a button or control belongs to that control; only the widget itself ends the call
		if (e.key === 'Escape' && e.target === e.currentTarget) {
			e.stopPropagation();
			hangUp();
		}
	}

	onMount(() => {
		void tick().then(() => root?.focus());
		if (!synth) dispatch({ type: 'no-speech-output' });
		void (async () => {
			if (!(await openMic()) || down) return;
			dispatch({ type: 'ready' });
			startListening();
		})();
		return shutdown;
	});

	const btn =
		'pressable flex h-11 w-11 shrink-0 items-center justify-center rounded-full border border-border bg-surface text-fg hover:bg-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent coarse:h-12 coarse:w-12';
	const avatarHint = $derived(
		phase === 'listening' ? 'Tap when you are done talking' : phase === 'speaking' ? 'Tap to interrupt' : status
	);
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<section
	bind:this={root}
	tabindex="-1"
	aria-label="Voice chat with {botName}"
	{onkeydown}
	class="fixed bottom-24 left-3 right-3 z-40 mx-auto flex max-w-sm flex-col items-center gap-3 rounded-3xl border border-border bg-surface/95 p-4 shadow-xl backdrop-blur-md outline-none sm:left-auto sm:right-6 sm:mx-0 sm:w-80"
	data-testid="call-widget"
	data-phase={phase}
>
	<div class="flex w-full items-center gap-3 {compact ? '' : 'flex-col'}">
		<button
			type="button"
			class="call-avatar relative flex shrink-0 items-center justify-center rounded-full outline-none focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-accent coarse:min-h-11 coarse:min-w-11"
			class:call-active={active}
			class:call-talking={talking}
			style="--lv: {level.toFixed(2)}"
			aria-label={avatarHint}
			disabled={phase !== 'listening' && phase !== 'speaking'}
			onclick={tapAvatar}
			data-testid="call-avatar"
		>
			<span class="call-ring" aria-hidden="true"></span>
			<BotAvatar {look} size={compact ? 40 : 88} />
		</button>
		<div class="min-w-0 {compact ? 'flex-1' : 'text-center'}">
			<p class="truncate text-sm font-medium text-fg">{botName}</p>
			<p class="text-sm text-muted" role="status" aria-live="polite" data-testid="call-status">{status}</p>
		</div>
	</div>

	{#if call.problem}
		<p class="text-center text-sm text-fg" role="alert" data-testid="call-problem">{status}</p>
	{:else if !compact}
		{#if call.silentReplies}
			<p class="text-center text-xs text-subtle" data-testid="call-silent">This browser can't read replies aloud. They appear in the chat.</p>
		{/if}
		{#if tapOnly}
			<p class="text-center text-xs text-subtle">Tap the picture when you are done talking.</p>
		{/if}
		{#if lines.length}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div class="max-h-40 w-full overflow-y-auto" role="region" aria-label="Transcript" tabindex="0" data-testid="call-transcript">
				<ul class="flex flex-col gap-1.5">
					{#each lines as l, i (i)}
						<li class="text-sm {l.who === 'you' ? 'text-right text-muted' : 'text-left text-fg'}">
							<span class="sr-only">{l.who === 'you' ? 'You: ' : `${botName}: `}</span><span class="line-clamp-3">{l.text}</span>
						</li>
					{/each}
				</ul>
			</div>
		{/if}
		<label class="flex items-center gap-2 text-xs text-subtle coarse:min-h-11">
			<input type="checkbox" checked={speakAloud} onchange={toggleSpeak} data-testid="call-speak" />
			Read replies aloud
		</label>
	{/if}

	<div class="flex items-center justify-center gap-3">
		{#if !call.problem}
			<button type="button" class="{btn} {call.muted ? 'border-border-strong bg-raised' : ''}" aria-pressed={call.muted} aria-label="Mute microphone" onclick={toggleMute} data-testid="call-mute">
				<Icon name={call.muted ? 'mic-off' : 'mic'} size={18} />
			</button>
			<button type="button" class={btn} aria-pressed={compact} aria-label="Open chat" title={compact ? 'Show call' : 'Open chat'} onclick={openChat} data-testid="call-chat">
				<Icon name="chat" size={18} />
			</button>
		{/if}
		<button
			type="button"
			class="pressable flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-danger text-white hover:opacity-90 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent coarse:h-12 coarse:w-12"
			aria-label={call.problem ? 'Close' : 'End call'}
			onclick={hangUp}
			data-testid="call-end"
		>
			<Icon name="phone-off" size={20} />
		</button>
	</div>
</section>

<style>
	.call-ring {
		position: absolute;
		inset: -6px;
		border-radius: 9999px;
		border: 2px solid currentColor;
		color: var(--accent, #6d5efc);
		opacity: 0;
		pointer-events: none;
	}
	.call-active .call-ring {
		opacity: 0.45;
		animation: call-pulse 2.2s ease-in-out infinite;
	}
	.call-talking .call-ring {
		opacity: 0.8;
		transform: scale(calc(1 + var(--lv) * 0.12));
	}
	@keyframes call-pulse {
		0%,
		100% {
			transform: scale(1);
			opacity: 0.45;
		}
		50% {
			transform: scale(1.08);
			opacity: 0.15;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.call-active .call-ring {
			animation: none;
		}
		.call-talking .call-ring {
			transform: none;
		}
	}
</style>
