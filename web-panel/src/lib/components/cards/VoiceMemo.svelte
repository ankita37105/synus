<script lang="ts">
	// A voice memo bubble body: play/pause, a 48-bar waveform (decoded with Web Audio, cached per file),
	// elapsed / total time, a 1x / 1.5x / 2x speed chip and a collapsible transcript. The audio comes
	// from the hub through the session as a blob: URL (loaded when scrolled into view). It uses
	// currentColor, so it sits inside the dark user pill or a grey bubble alike.
	import { tick } from 'svelte';
	import { fetchBlob, fileUrl } from '$lib/api';
	import Icon from '../Icon.svelte';
	import {
		WAVE_BARS,
		audioMimeOf,
		cachePeaks,
		cachedPeaks,
		decodePeaks,
		formatClock,
		nextSpeed,
		speedLabel
	} from './voiceMemo';

	interface Props {
		/** the hub file id of the recording */
		id: string;
		name: string;
		transcript?: string;
		/** known length in ms (e.g. just recorded); else read from the audio */
		durationMs?: number;
		class?: string;
	}
	let { id, name, transcript = '', durationMs, class: cls = '' }: Props = $props();

	let host = $state<HTMLDivElement | null>(null);
	let audio = $state<HTMLAudioElement | null>(null);
	let src = $state('');
	let phase = $state<'idle' | 'loading' | 'ready' | 'error'>('idle');
	let peaks = $state<number[]>(untrackedPeaks());
	let playing = $state(false);
	let now = $state(0);
	let total = $state(0);
	let speed = $state(1);
	let showText = $state(true);
	let fullText = $state(false);
	let textEl = $state<HTMLElement | null>(null);
	let overflows = $state(false);
	const textId = `vm-text-${Math.random().toString(36).slice(2, 9)}`;

	// "Show more" appears only when the clipped transcript really is taller than its box
	$effect(() => {
		void transcript;
		void showText;
		const el = textEl;
		if (!el || fullText) return;
		overflows = el.scrollHeight > el.clientHeight + 1;
	});

	function untrackedPeaks(): number[] {
		return Array.from({ length: WAVE_BARS }, () => 0.18);
	}

	$effect(() => {
		const known = cachedPeaks(id);
		if (known) peaks = known;
		if (durationMs && !total) total = durationMs / 1000;
	});

	let loading: Promise<void> | null = null;
	/** one load, shared by the scroll observer and the first Play tap */
	function load(): Promise<void> {
		if (!loading) loading = doLoad();
		return loading;
	}
	async function doLoad() {
		if (phase !== 'idle') return;
		phase = 'loading';
		try {
			const mime = audioMimeOf(name);
			// the blob is fetched once; the same bytes feed the player and the waveform
			let blob = await fetchBlob(fileUrl(id));
			if (mime && blob.type !== mime) blob = new Blob([blob], { type: mime });
			src = URL.createObjectURL(blob);
			if (!cachedPeaks(id)) {
				const d = await decodePeaks(blob);
				if (d) {
					cachePeaks(id, d.peaks);
					peaks = d.peaks;
					if (!total && Number.isFinite(d.duration)) total = d.duration;
				}
			}
			phase = 'ready';
		} catch {
			phase = 'error';
		}
	}

	$effect(() => {
		if (!host) return;
		if (typeof IntersectionObserver === 'undefined') {
			void load();
			return;
		}
		const io = new IntersectionObserver(
			(entries) => {
				if (entries.some((e) => e.isIntersecting)) {
					io.disconnect();
					void load();
				}
			},
			{ rootMargin: '200px' }
		);
		io.observe(host);
		return () => io.disconnect();
	});
	$effect(() => {
		const u = src;
		return () => {
			if (u) URL.revokeObjectURL(u);
		};
	});
	$effect(() => {
		if (audio) audio.playbackRate = speed;
	});

	async function toggle() {
		await load();
		// the <audio> element is rendered once src is set
		await tick();
		if (!audio) return;
		if (audio.paused) {
			try {
				await audio.play();
			} catch {
				/* autoplay rules or a bad file: the error state shows below */
			}
		} else audio.pause();
	}
	function seekTo(ratio: number) {
		if (!audio || !total) return;
		audio.currentTime = Math.max(0, Math.min(1, ratio)) * total;
		now = audio.currentTime;
	}
	let dragging = false;
	function seekFromPointer(e: PointerEvent) {
		const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
		if (r.width > 0) seekTo((e.clientX - r.left) / r.width);
	}
	function onWaveDown(e: PointerEvent) {
		dragging = true;
		try {
			(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId);
		} catch {
			/* synthetic pointers have no capture */
		}
		seekFromPointer(e);
	}
	function onWaveMove(e: PointerEvent) {
		if (dragging) seekFromPointer(e);
	}
	function onWaveUp(e: PointerEvent) {
		dragging = false;
		try {
			(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId);
		} catch {
			/* not captured */
		}
	}
	function onWaveKey(e: KeyboardEvent) {
		const t = total || 1;
		if (e.key === 'ArrowRight') seekTo((now + 5) / t);
		else if (e.key === 'ArrowLeft') seekTo((now - 5) / t);
		else if (e.key === 'PageUp') seekTo((now + 15) / t);
		else if (e.key === 'PageDown') seekTo((now - 15) / t);
		else if (e.key === 'Home') seekTo(0);
		else if (e.key === 'End') seekTo(1);
		else return;
		e.preventDefault();
	}
	function onMeta() {
		if (audio && Number.isFinite(audio.duration) && audio.duration > 0) total = audio.duration;
	}

	const ratio = $derived(total > 0 ? Math.min(1, now / total) : 0);
	const playedBars = $derived(Math.round(ratio * peaks.length));
	const clock = $derived(playing || now > 0 ? `${formatClock(now)} / ${formatClock(total)}` : formatClock(total));
</script>

<div bind:this={host} class="w-[min(19rem,68vw)] max-w-full {cls}" data-testid="voice-memo" data-state={phase}>
	<div class="flex h-11 items-center gap-1.5">
		<span class="inline-flex h-8 shrink-0 items-center rounded-full" style="background: color-mix(in srgb, currentColor 14%, transparent)">
			<button
				type="button"
				class="pressable flex h-8 w-8 coarse:h-11 coarse:w-11 items-center justify-center rounded-full"
				aria-label={playing ? 'Pause voice memo' : 'Play voice memo'}
				disabled={phase === 'error'}
				onclick={toggle}
				data-testid="voice-memo-play"
			>
				{#if playing}
					<Icon name="pause" size={12} class="fill-current" />
				{:else}
					<Icon name="play" size={12} class="fill-current" />
				{/if}
			</button>
			<button
				type="button"
				class="pressable h-8 coarse:h-11 min-w-[2.25rem] rounded-r-full pr-2.5 pl-1 text-sm tabular-nums"
				aria-label="Playback speed {speedLabel(speed)}, change"
				onclick={() => (speed = nextSpeed(speed))}
				data-testid="voice-memo-speed"
			>{speedLabel(speed)}</button>
		</span>
		<div
			class="flex h-8 coarse:h-11 min-w-0 flex-1 cursor-pointer touch-none items-center gap-px"
			role="slider"
			tabindex="0"
			aria-label="Voice memo position"
			aria-disabled={phase !== 'ready'}
			aria-valuemin={0}
			aria-valuemax={Math.round(total)}
			aria-valuenow={Math.round(now)}
			aria-valuetext="{formatClock(now)} of {formatClock(total)}"
			onpointerdown={onWaveDown}
			onpointermove={onWaveMove}
			onpointerup={onWaveUp}
			onpointercancel={onWaveUp}
			onkeydown={onWaveKey}
			data-testid="voice-memo-wave"
		>
			{#each peaks as p, i (i)}
				<span class="block min-w-[2px] flex-1 rounded-full bg-current" style="height: {Math.round(8 + p * 22)}px; opacity: {i < playedBars ? 1 : 0.55}"></span>
			{/each}
		</div>
		<span class="shrink-0 text-sm tabular-nums opacity-80" data-testid="voice-memo-time">{clock}</span>
		<button
			type="button"
			class="pressable flex h-8 w-7 coarse:h-11 coarse:w-11 shrink-0 items-center justify-center rounded-full opacity-70 hover:opacity-100"
			aria-label={showText ? 'Hide transcript' : 'Show transcript'}
			aria-expanded={showText}
			onclick={() => (showText = !showText)}
			data-testid="voice-memo-toggle"
		>
			<Icon name="chevron-down" size={14} class="transition-transform {showText ? 'rotate-180' : ''}" />
		</button>
	</div>
	{#if phase === 'error'}
		<p class="mt-1 text-sm opacity-80" data-testid="voice-memo-error">Could not load the recording.</p>
	{/if}
	{#if showText}
		{#if transcript}
			<p
				bind:this={textEl}
				id={textId}
				class="relative mt-1 block w-full whitespace-pre-wrap text-left text-[15px] leading-relaxed opacity-80 {fullText ? '' : 'max-h-[5.5rem] overflow-hidden'}"
				style={fullText || !overflows ? '' : 'mask-image: linear-gradient(to bottom, #000 55%, transparent); -webkit-mask-image: linear-gradient(to bottom, #000 55%, transparent)'}
				data-testid="voice-memo-transcript"
			>{transcript}</p>
			{#if overflows || fullText}
				<button
					type="button"
					class="pressable mt-0.5 min-h-6 coarse:min-h-11 rounded px-1 text-sm underline opacity-80 hover:opacity-100"
					aria-expanded={fullText}
					aria-controls={textId}
					onclick={() => (fullText = !fullText)}
					data-testid="voice-memo-more"
				>{fullText ? 'Show less' : 'Show more'}</button>
			{/if}
		{:else}
			<p class="mt-1 text-sm opacity-70" data-testid="voice-memo-transcript">No transcript.</p>
		{/if}
	{/if}
	{#if src}
		<audio
			bind:this={audio}
			{src}
			preload="metadata"
			class="hidden"
			onplay={() => (playing = true)}
			onpause={() => (playing = false)}
			onended={() => {
				playing = false;
				now = 0;
			}}
			ontimeupdate={() => (now = audio?.currentTime ?? 0)}
			onloadedmetadata={onMeta}
			ondurationchange={onMeta}
			onerror={() => (phase = 'error')}
		></audio>
	{/if}
</div>
