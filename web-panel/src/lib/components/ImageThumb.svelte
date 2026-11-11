<script lang="ts">
	// An image from the hub as an inline thumbnail (max 320px). It loads only when scrolled into
	// view, through the session (credentials) as a blob: URL, and opens in a lightbox with zoom.
	import { fetchBlob, fileUrl } from '$lib/api';
	import { mediaUrl } from '$lib/util/files';
	import Icon from './Icon.svelte';
	import Modal from './Modal.svelte';

	interface Props {
		id: string;
		name: string;
		mime?: string;
	}
	let { id, name, mime = '' }: Props = $props();

	let host = $state<HTMLSpanElement | null>(null);
	let src = $state('');
	let phase = $state<'idle' | 'loading' | 'ready' | 'error'>('idle');
	let open = $state(false);
	let zoom = $state(1);

	async function load() {
		if (phase !== 'idle') return;
		phase = 'loading';
		try {
			const type = mime.startsWith('image/') ? mime : /\.svg$/i.test(name) ? 'image/svg+xml' : '';
			src = await mediaUrl(fileUrl(id), type, fetchBlob);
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
		const url = src;
		return () => {
			if (url) URL.revokeObjectURL(url);
		};
	});

	const clamp = (z: number) => Math.min(4, Math.max(0.5, Math.round(z * 100) / 100));
	function show() {
		zoom = 1;
		open = true;
	}
</script>

<span bind:this={host} class="inline-block max-w-full align-top" data-testid="image-thumb" data-state={phase}>
	{#if phase === 'ready'}
		<button
			type="button"
			class="pressable block overflow-hidden rounded-lg border border-border bg-raised"
			aria-label="View {name}"
			aria-haspopup="dialog"
			onclick={show}
		>
			<img {src} alt={name} class="block h-auto max-h-80 w-auto max-w-full object-contain" style="max-width: min(320px, 100%)" data-testid="image-thumb-img" />
		</button>
	{:else if phase === 'error'}
		<span class="inline-flex h-10 items-center gap-2 rounded-lg border border-border bg-raised px-3 text-sm text-subtle" role="img" aria-label="{name} could not be loaded">
			<Icon name="image" size={15} /> <span class="truncate">{name}</span> could not load
		</span>
	{:else}
		<span class="flex h-28 w-40 items-center justify-center rounded-lg border border-border bg-raised text-subtle" role="img" aria-label="Loading {name}">
			<Icon name="image" size={20} />
		</span>
	{/if}
</span>

<Modal {open} title={name} width="max-w-4xl" onclose={() => (open = false)}>
	<div class="flex items-center justify-center gap-1 pb-3" role="toolbar" aria-label="Zoom">
		<button type="button" class="pressable flex h-8 w-8 items-center justify-center rounded-full border border-border text-muted hover:bg-hover hover:text-fg disabled:opacity-40" aria-label="Zoom out" disabled={zoom <= 0.5} onclick={() => (zoom = clamp(zoom / 1.25))}><Icon name="zoom-out" size={15} /></button>
		<button type="button" class="pressable h-8 min-w-14 rounded-full border border-border px-3 text-sm text-muted hover:bg-hover hover:text-fg" aria-label="Reset zoom" data-testid="zoom-level" onclick={() => (zoom = 1)}>{Math.round(zoom * 100)}%</button>
		<button type="button" class="pressable flex h-8 w-8 items-center justify-center rounded-full border border-border text-muted hover:bg-hover hover:text-fg disabled:opacity-40" aria-label="Zoom in" disabled={zoom >= 4} onclick={() => (zoom = clamp(zoom * 1.25))}><Icon name="zoom-in" size={15} /></button>
	</div>
	<div class="max-h-[70vh] overflow-auto rounded-lg bg-raised p-2 text-center">
		{#if src}
			<img {src} alt={name} class="inline-block h-auto max-w-none" style:width="{zoom * 100}%" style:max-width={zoom <= 1 ? '100%' : 'none'} data-testid="lightbox-img" />
		{/if}
	</div>
</Modal>
