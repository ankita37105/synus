<script lang="ts">
	// A file the agent created (or the user uploaded): icon by type, name, size, Preview (web pages,
	// SVG, Markdown, text and code, CSV, JSON, images, PDF: opens the side panel), Download and, for
	// PDFs and images, Open (new tab). Images also show an inline thumbnail with a lightbox.
	// Downloads are a plain same-origin link (the session cookie authorises it and the hub answers
	// with Content-Disposition: attachment). Mock mode has no real URL, so it saves through fetch.
	import { fetchBlob, fileUrl, MOCK, type FileInfo } from '$lib/api';
	import { toast } from '$lib/state/toast.svelte';
	import { preview } from '$lib/state/preview.svelte';
	import { canPreview, previewKind, wrapperDoc, svgDoc } from '$lib/util/preview';
	import { KIND_ICON, KIND_LABEL, canOpen, fileKind, fileSize, isImage, openViaFetch, saveViaFetch } from '$lib/util/files';
	import Icon from './Icon.svelte';
	import ImageThumb from './ImageThumb.svelte';

	interface Props {
		file: FileInfo;
		ondelete?: () => void;
		/** called after the preview panel was opened on this file (the Files dialog closes itself) */
		onpreview?: () => void;
	}
	let { file, ondelete, onpreview }: Props = $props();

	const kind = $derived(fileKind(file.name, file.mime));
	const href = $derived(fileUrl(file.id));
	const image = $derived(isImage(file.name, file.mime));
	const openable = $derived(canOpen(file.name, file.mime));
	const previewable = $derived(canPreview(file.name, file.mime));
	const showing = $derived(preview.file?.id === file.id);
	function showPreview() {
		preview.show(file);
		onpreview?.();
	}

	async function onclick(e: MouseEvent) {
		if (!MOCK) return;
		e.preventDefault();
		try {
			await saveViaFetch(href, file.name, fetchBlob);
		} catch (err) {
			toast.err(err);
		}
	}
	async function open() {
		try {
			// an SVG opened as a top-level blob: page would run its scripts with the Synus origin
			if (previewKind(file.name, file.mime) === 'svg') {
				const svg = await (await fetchBlob(href)).text();
				const page = new Blob([wrapperDoc(file.name, svgDoc(svg))], { type: 'text/html' });
				await openViaFetch(href, 'text/html', async () => page);
				return;
			}
			await openViaFetch(href, file.mime, fetchBlob);
		} catch (err) {
			toast.err(err);
		}
	}
	const pill = 'pressable inline-flex h-8 items-center gap-1.5 rounded-full border border-border px-3 text-sm text-fg hover:border-border-strong hover:bg-hover';
</script>

<div class="rounded-lg border border-border bg-surface px-3.5 py-2.5" data-testid="file-card" data-kind={kind}>
	{#if image}
		<div class="mb-2.5"><ImageThumb id={file.id} name={file.name} mime={file.mime} /></div>
	{/if}
	<div class="flex items-center gap-3">
		<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border border-border text-muted" title={KIND_LABEL[kind]}>
			<Icon name={KIND_ICON[kind]} size={17} />
		</span>
		<div class="min-w-0 flex-1">
			<p class="truncate text-label" data-testid="file-name">{file.name}</p>
			<p class="text-xs text-subtle" data-testid="file-kind">{KIND_LABEL[kind]} · {fileSize(file.size)}</p>
		</div>
		{#if previewable}
			<button type="button" class="{pill} {showing ? 'border-border-strong bg-hover' : ''}" data-testid="file-preview" aria-label="Preview {file.name}" aria-pressed={showing} onclick={showPreview}>
				<Icon name="eye" size={14} /><span class="hidden sm:inline">Preview</span>
			</button>
		{/if}
		{#if openable}
			<button type="button" class={pill} data-testid="file-open" aria-label="Open {file.name} in a new tab" onclick={open}>
				<Icon name="external" size={14} /><span class="hidden sm:inline">Open</span>
			</button>
		{/if}
		<a {href} download={file.name} {onclick} data-testid="file-download" class={pill} aria-label="Download {file.name}">
			<Icon name="download" size={14} /> Download
		</a>
		{#if ondelete}
			<button type="button" class="pressable flex h-8 w-8 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-danger" aria-label="Delete {file.name}" onclick={ondelete}>
				<Icon name="trash" size={15} />
			</button>
		{/if}
	</div>
</div>
