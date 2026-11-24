<script lang="ts">
	// A file preview beside the chat, like an artifact panel: a right-side column on wide screens,
	// a full-screen sheet on phones. Preview / Code tabs, a Desktop / Mobile width for web pages,
	// Copy code, Download, Open in new tab and Close.
	//
	// HTML and SVG run in <iframe sandbox="allow-scripts" srcdoc> with no allow-same-origin, so the
	// page gets an opaque origin and cannot touch the Synus session; a CSP meta tag (connect-src
	// 'none') is put first in its <head>. Bytes are loaded through the session with fetchBlob.
	import { fetchBlob, fileUrl, type FileInfo } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { KIND_LABEL, fileKind, fileSize } from '$lib/util/files';
	import { isTextKind, parseCsv, prettyJson, previewKind, sandboxDoc, svgDoc, wrapperDoc } from '$lib/util/preview';
	import Icon from './Icon.svelte';
	import Markdown from './Markdown.svelte';
	import Spinner from './Spinner.svelte';

	interface Props {
		file: FileInfo;
		onclose: () => void;
	}
	let { file, onclose }: Props = $props();

	const kind = $derived(previewKind(file.name, file.mime));
	const textual = $derived(isTextKind(kind));
	// Code tab only where the preview is not the source itself
	const hasTabs = $derived(kind === 'html' || kind === 'svg' || kind === 'markdown' || kind === 'csv' || kind === 'json');
	const sized = $derived(kind === 'html' || kind === 'svg');

	let tab = $state<'preview' | 'code'>('preview');
	let width = $state<'desktop' | 'mobile'>('desktop');
	let phase = $state<'loading' | 'ready' | 'error'>('loading');
	let blob = $state<Blob | null>(null);
	let text = $state('');
	let mediaSrc = $state('');
	let copied = $state(false);

	const mimeFor = (k: typeof kind, m: string) =>
		k === 'pdf' ? 'application/pdf' : k === 'svg' ? 'image/svg+xml' : k === 'image' && m.startsWith('image/') ? m : m || 'application/octet-stream';

	// load (again) whenever another file is shown
	$effect(() => {
		const id = file.id;
		const k = kind;
		const mime = file.mime;
		let gone = false;
		let url = '';
		phase = 'loading';
		tab = 'preview';
		text = '';
		blob = null;
		mediaSrc = '';
		void (async () => {
			try {
				let b = await fetchBlob(fileUrl(id));
				if (gone) return;
				const type = mimeFor(k, mime);
				if (b.type !== type && (k === 'pdf' || k === 'image' || k === 'svg')) b = new Blob([b], { type });
				blob = b;
				if (isTextKind(k)) text = await b.text();
				if (gone) return;
				if (k === 'image' || k === 'pdf') {
					url = URL.createObjectURL(b);
					mediaSrc = url;
				}
				phase = 'ready';
			} catch {
				if (!gone) phase = 'error';
			}
		})();
		return () => {
			gone = true;
			if (url) URL.revokeObjectURL(url);
		};
	});

	const srcdoc = $derived(kind === 'html' ? sandboxDoc(text) : kind === 'svg' ? svgDoc(text) : '');
	const source = $derived(kind === 'json' ? prettyJson(text) : text);
	const rows = $derived(kind === 'csv' && phase === 'ready' ? parseCsv(text) : []);

	async function copy() {
		try {
			await navigator.clipboard.writeText(text);
			copied = true;
			setTimeout(() => (copied = false), 1400);
		} catch {
			toast.err('Could not copy to the clipboard.');
		}
	}

	function openBlobUrl(b: Blob, download?: string) {
		const href = URL.createObjectURL(b);
		const a = document.createElement('a');
		a.href = href;
		if (download) a.download = download;
		else {
			a.target = '_blank';
			a.rel = 'noopener noreferrer';
		}
		document.body.appendChild(a);
		a.click();
		a.remove();
		setTimeout(() => URL.revokeObjectURL(href), 60_000);
	}

	function download() {
		if (blob) openBlobUrl(blob, file.name);
	}

	function openTab() {
		if (!blob) return;
		// untrusted web pages stay inside a sandboxed frame on a page of our own; text opens as plain text
		if (kind === 'html' || kind === 'svg') openBlobUrl(new Blob([wrapperDoc(file.name, srcdoc)], { type: 'text/html' }));
		else if (textual) openBlobUrl(new Blob([text], { type: 'text/plain;charset=utf-8' }));
		else openBlobUrl(blob);
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Escape' && !e.defaultPrevented) {
			const t = e.target as HTMLElement | null;
			if (t?.closest('[role="dialog"]:not([data-preview])') || t?.closest('[role="menu"]')) return;
			onclose();
		}
	}

	const iconBtn = 'pressable flex h-8 w-8 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg disabled:opacity-40';
	const label = $derived(KIND_LABEL[fileKind(file.name, file.mime)]);
</script>

<svelte:window {onkeydown} />

<aside
	class="fixed inset-0 z-modal flex flex-col bg-bg md:static md:inset-auto md:z-auto md:h-full md:w-[min(50%,56rem)] md:min-w-[22rem] md:shrink-0 md:border-l md:border-border"
	aria-label="Preview of {file.name}"
	data-testid="preview-panel"
	data-preview
	data-kind={kind ?? ''}
>
	<header class="flex h-12 shrink-0 items-center gap-2 border-b border-border px-3">
		<div class="min-w-0 flex-1 pl-1">
			<p class="truncate text-label" data-testid="preview-name">{file.name}</p>
			<p class="truncate text-xs text-subtle">{label} · {fileSize(file.size)}</p>
		</div>
		{#if hasTabs}
			<div role="tablist" aria-label="View" class="inline-flex gap-0.5 rounded-full border border-border p-0.5">
				{#each [{ v: 'preview', l: 'Preview', i: 'eye' }, { v: 'code', l: 'Code', i: 'code' }] as const as t (t.v)}
					<button type="button" role="tab" aria-selected={tab === t.v} data-testid="preview-tab-{t.v}" class="pressable inline-flex h-7 items-center gap-1.5 rounded-full px-3 text-sm {tab === t.v ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}" onclick={() => (tab = t.v)}>
						<Icon name={t.i} size={13} /> {t.l}
					</button>
				{/each}
			</div>
		{/if}
		{#if sized && tab === 'preview'}
			<div role="group" aria-label="Preview width" class="hidden gap-0.5 rounded-full border border-border p-0.5 sm:inline-flex">
				<button type="button" aria-pressed={width === 'desktop'} aria-label="Desktop width" title="Desktop width" data-testid="preview-width-desktop" class="pressable flex h-7 w-7 items-center justify-center rounded-full {width === 'desktop' ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}" onclick={() => (width = 'desktop')}><Icon name="monitor" size={14} /></button>
				<button type="button" aria-pressed={width === 'mobile'} aria-label="Mobile width" title="Mobile width" data-testid="preview-width-mobile" class="pressable flex h-7 w-7 items-center justify-center rounded-full {width === 'mobile' ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}" onclick={() => (width = 'mobile')}><Icon name="phone" size={14} /></button>
			</div>
		{/if}
		<div class="flex items-center">
			{#if textual}
				<button type="button" class={iconBtn} aria-label={copied ? 'Copied' : 'Copy code'} title={copied ? 'Copied' : 'Copy code'} data-testid="preview-copy" disabled={phase !== 'ready'} onclick={copy}><Icon name={copied ? 'check' : 'copy'} size={15} /></button>
			{/if}
			<button type="button" class={iconBtn} aria-label="Download {file.name}" title="Download" data-testid="preview-download" disabled={phase !== 'ready'} onclick={download}><Icon name="download" size={15} /></button>
			<button type="button" class={iconBtn} aria-label="Open in new tab" title="Open in new tab" data-testid="preview-open" disabled={phase !== 'ready'} onclick={openTab}><Icon name="external" size={15} /></button>
			<button type="button" class={iconBtn} aria-label="Close preview" title="Close (Esc)" data-testid="preview-close" onclick={onclose}><Icon name="x" size={16} /></button>
		</div>
	</header>

	<div class="min-h-0 flex-1 overflow-auto {sized && tab === 'preview' ? 'bg-surface' : ''}" data-testid="preview-body">
		{#if phase === 'loading'}
			<div class="flex h-full items-center justify-center text-subtle"><Spinner size={18} /></div>
		{:else if phase === 'error'}
			<p class="m-6 rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">This file could not be loaded. Try Download instead.</p>
		{:else if tab === 'code' || (textual && !hasTabs)}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<pre tabindex="0" aria-label="Source of {file.name}" data-testid="preview-code" class="min-h-full whitespace-pre-wrap break-words px-4 py-3 font-mono text-[12.5px] leading-relaxed text-fg" style="letter-spacing:0">{source}</pre>
		{:else if kind === 'html' || kind === 'svg'}
			<div class="flex h-full justify-center {width === 'mobile' ? 'p-4' : ''}">
				<!-- Explicit white canvas (not a theme token): previews are user HTML/SVG that assumes a white page. -->
				<iframe
					title="Preview of {file.name}"
					sandbox="allow-scripts"
					referrerpolicy="no-referrer"
					{srcdoc}
					data-testid="preview-frame"
					data-width={width}
					class="h-full border-0 bg-[#fff] {width === 'mobile' ? 'w-[390px] max-w-full rounded-lg border border-border shadow-pop' : 'w-full'}"
				></iframe>
			</div>
		{:else if kind === 'markdown'}
			<div class="mx-auto max-w-col px-6 py-5 text-base"><Markdown source={text} /></div>
		{:else if kind === 'json'}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<pre tabindex="0" aria-label="Formatted {file.name}" class="whitespace-pre-wrap break-words px-4 py-3 font-mono text-[12.5px] leading-relaxed text-fg" style="letter-spacing:0">{source}</pre>
		{:else if kind === 'csv'}
			{#if rows.length}
				<table class="w-max min-w-full border-collapse text-sm" data-testid="preview-table">
					<thead class="sticky top-0 bg-raised">
						<tr>{#each rows[0] ?? [] as h, i (i)}<th class="border-b border-border px-3 py-1.5 text-left font-medium">{h}</th>{/each}</tr>
					</thead>
					<tbody>
						{#each rows.slice(1) as r, ri (ri)}
							<tr class="hover:bg-hover">{#each r as c, ci (ci)}<td class="border-b border-border px-3 py-1.5 text-muted">{c}</td>{/each}</tr>
						{/each}
					</tbody>
				</table>
			{:else}
				<p class="m-6 text-sm text-muted">This file is empty.</p>
			{/if}
		{:else if kind === 'image'}
			<div class="flex min-h-full items-center justify-center p-6"><img src={mediaSrc} alt={file.name} class="max-h-full max-w-full rounded-md" /></div>
		{:else if kind === 'pdf'}
			<object data={mediaSrc} type="application/pdf" title={file.name} class="h-full w-full" data-testid="preview-pdf">
				<p class="m-6 text-sm text-muted">This browser cannot show PDFs here. Use Open in new tab or Download.</p>
			</object>
		{:else}
			<p class="m-6 text-sm text-muted">No preview for this kind of file. Use Download.</p>
		{/if}
	</div>
</aside>
