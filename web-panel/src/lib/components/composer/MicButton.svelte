<script lang="ts">
	// Round mic button for the composer. Idle: an inverse-filled pill. Click to record (asks for the
	// mic once), click again to stop; Escape throws the recording away. Stops by itself at maxMs.
	// Yields an audio Blob (onrecorded): the composer attaches it as a file until the hub can
	// transcribe (POST /api/transcribe, Phase 4). Logic lives in ./recorder.ts.
	import { untrack } from 'svelte';
	import {
		DEFAULT_MAX_MS,
		ERROR_TEXT,
		Recorder,
		browserEnv,
		formatElapsed,
		type RecorderEnv,
		type RecorderSnapshot
	} from './recorder';

	interface Props {
		/** longest recording, then it stops by itself (default 2 minutes) */
		maxMs?: number;
		disabled?: boolean;
		/** browser APIs; pass fakes in tests (default: the real browser) */
		env?: RecorderEnv;
		/** design kit only: show this state, no recording */
		preview?: RecorderSnapshot;
		/** show the error message next to the button (default); off when the parent shows it via onerror */
		inlineMessage?: boolean;
		onrecorded?: (blob: Blob, durationMs: number) => void;
		onstatechange?: (s: RecorderSnapshot) => void;
		/** the message to show (null when it clears) */
		onerror?: (message: string | null) => void;
		/** button names when idle / when the browser cannot record (default: "Record a voice message") */
		idleLabel?: string;
		unavailableLabel?: string;
		class?: string;
	}
	let {
		maxMs = DEFAULT_MAX_MS,
		disabled = false,
		env,
		preview,
		inlineMessage = true,
		onrecorded,
		onstatechange,
		onerror,
		idleLabel = 'Record a voice message',
		unavailableLabel = 'Voice messages unavailable',
		class: cls = ''
	}: Props = $props();

	const uid = $props.id();
	let live = $state<RecorderSnapshot>({ state: 'idle', elapsedMs: 0 });
	let announce = $state('');
	let rec: Recorder | null = null;

	// one recorder per mount (and per env), browser only
	$effect(() => {
		const e = env ?? browserEnv();
		const max = maxMs;
		const r = untrack(
			() =>
				new Recorder({
					env: e,
					maxMs: max,
					onchange: (s) => {
						const prev = live;
						live = s;
						onstatechange?.(s);
						speak(prev, s);
					},
					onrecorded: (blob, ms) => onrecorded?.(blob, ms)
				})
		);
		rec = r;
		live = r.snapshot;
		void r.checkPermission();
		return () => {
			r.dispose();
			if (rec === r) rec = null;
		};
	});

	// A permission problem found on mount stays quiet until the user actually taps the mic.
	let tried = $state(false);

	const snap = $derived(preview ?? live);
	const active = $derived(snap.state === 'requesting' || snap.state === 'recording' || snap.state === 'stopping');
	const recording = $derived(snap.state === 'recording' || snap.state === 'stopping');
	const message = $derived(
		snap.state === 'error' && snap.error && (tried || preview || snap.error === 'unsupported')
			? ERROR_TEXT[snap.error]
			: null
	);
	const unavailable = $derived(snap.state === 'error' && snap.error === 'unsupported');
	const time = $derived(formatElapsed(snap.elapsedMs));
	const label = $derived(
		unavailable
			? unavailableLabel
			: snap.state === 'requesting'
				? 'Waiting for microphone access'
				: recording
					? `Stop recording, ${time} of ${formatElapsed(maxMs)}`
					: idleLabel
	);

	$effect(() => {
		onerror?.(message);
	});

	function speak(prev: RecorderSnapshot, s: RecorderSnapshot) {
		if (s.state === 'recording' && prev.state !== 'recording') announce = 'Recording 0:00. Press Escape to discard.';
		else if (s.state === 'recording' && Math.floor(s.elapsedMs / 10_000) > Math.floor(prev.elapsedMs / 10_000))
			announce = `Recording ${formatElapsed(s.elapsedMs)}`;
		else if (s.state === 'idle' && prev.state === 'stopping') announce = `Voice message recorded, ${formatElapsed(prev.elapsedMs)}`;
		else if (s.state === 'idle' && (prev.state === 'recording' || prev.state === 'requesting')) announce = 'Recording discarded';
		else if (s.state === 'error' && s.error) announce = ERROR_TEXT[s.error];
	}

	function click() {
		if (preview || disabled || !rec) return;
		tried = true;
		const s = rec.snapshot.state;
		if (s === 'recording') rec.stop();
		else if (s === 'requesting') rec.cancel();
		else if (s === 'idle') void rec.start();
		else if (s === 'error' && rec.snapshot.error !== 'unsupported') {
			// the user may have allowed the mic since: try again
			rec.reset();
			void rec.start();
		}
	}

	function onWindowKey(e: KeyboardEvent) {
		if (e.key !== 'Escape' || preview || !rec) return;
		const s = rec.snapshot.state;
		if (s !== 'recording' && s !== 'requesting') return;
		e.preventDefault();
		e.stopPropagation();
		rec.cancel();
	}

	export function cancel() {
		rec?.cancel();
	}
	export function stop() {
		rec?.stop();
	}
</script>

<svelte:window onkeydown={onWindowKey} />

<span class="inline-flex items-center gap-2 {cls}" data-testid="mic" data-state={snap.state} data-error={snap.error}>
	{#if active}
		<span class="inline-flex items-center gap-1.5 font-mono text-meta tabular-nums text-danger" aria-hidden="true" data-testid="mic-timer">
			<span class="mic-dot h-1.5 w-1.5 rounded-full bg-danger"></span>
			{snap.state === 'requesting' ? 'Allow mic…' : time}
		</span>
	{/if}
	{#if message && inlineMessage}
		<span id="{uid}-msg" class="max-w-[240px] text-micro text-muted" data-testid="mic-message">{message}</span>
	{/if}
	<button
		type="button"
		class="mic pressable relative flex h-9 w-9 coarse:h-11 coarse:w-11 shrink-0 items-center justify-center rounded-full focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring
			{recording
			? 'mic-recording bg-danger-soft text-danger'
			: snap.state === 'requesting'
				? 'bg-raised text-muted'
				: snap.state === 'error'
					? 'bg-raised text-subtle'
					: 'bg-inverse text-on-inverse hover:opacity-85'}
			{unavailable || disabled ? 'cursor-not-allowed opacity-60' : ''}"
		aria-label={label}
		aria-pressed={active}
		aria-disabled={unavailable || disabled || undefined}
		aria-describedby={message && inlineMessage ? `${uid}-msg` : undefined}
		title={message ?? (recording ? 'Stop (Escape discards)' : idleLabel)}
		data-testid="mic-button"
		onclick={click}
	>
		{#if recording}
			<svg width="12" height="12" viewBox="0 0 12 12" aria-hidden="true"><rect x="1" y="1" width="10" height="10" rx="2.5" fill="currentColor" /></svg>
		{:else}
			<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
				<rect x="9" y="3" width="6" height="11.5" rx="3" />
				<path d="M5.5 11a6.5 6.5 0 0 0 13 0M12 17.5V21" />
				{#if snap.state === 'error'}<path d="M4 4l16 16" />{/if}
			</svg>
		{/if}
	</button>
	<span class="sr-only" role="status" aria-live="polite" data-testid="mic-live">{announce}</span>
</span>

<style>
	.mic-recording::after {
		content: '';
		position: absolute;
		inset: -3px;
		border-radius: 9999px;
		border: 2px solid var(--st-error-soft);
		box-shadow: 0 0 0 0 var(--st-error-soft);
		animation: mic-ring 1.6s var(--ease) infinite;
		pointer-events: none;
	}
	.mic-dot {
		animation: mic-blink 1.2s ease-in-out infinite;
	}
	@keyframes mic-ring {
		0% {
			box-shadow: 0 0 0 0 var(--st-error-soft);
		}
		70% {
			box-shadow: 0 0 0 8px transparent;
		}
		100% {
			box-shadow: 0 0 0 0 transparent;
		}
	}
	@keyframes mic-blink {
		50% {
			opacity: 0.35;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.mic-recording::after {
			animation: none;
			box-shadow: 0 0 0 4px var(--st-error-soft);
		}
		.mic-dot {
			animation: none;
		}
	}
</style>
