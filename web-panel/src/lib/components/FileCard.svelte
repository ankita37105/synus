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
		/** extra text for the meta line, e.g. the path a helper wrote it to */
		meta?: string;
	}
	let { file, ondelete, onpreview, meta }: Props = $props();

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
	const sizeText = $derived(file.size > 0 ? fileSize(file.size) : '');
	const metaText = $derived([KIND_LABEL[kind], sizeText, meta ?? ''].filter(Boolean).join(' · '));
	// icon-first controls: quiet until hovered, labels from sm up
	const pill = 'pressable inline-flex h-8 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg';
</script>

<div
	class="group rounded-card border border-border bg-surface px-3 py-2.5 transition-colors duration-fast hover:border-border-strong {showing ? 'border-border-strong' : ''}"
	data-testid="file-card"
	data-kind={kind}
>
	{#if image}
		<div class="mb-2.5"><ImageThumb id={file.id} name={file.name} mime={file.mime} /></div>
	{/if}
	<div class="flex items-center gap-3">
		{#if previewable}
			<!-- the whole row previews on click (mouse convenience); keyboard users have the Preview button -->
			<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
			<div class="flex min-w-0 flex-1 cursor-pointer items-center gap-3" data-testid="file-row-preview" onclick={showPreview}>
				<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-md bg-raised text-muted" title={KIND_LABEL[kind]}>
					<Icon name={KIND_ICON[kind]} size={17} />
				</span>
				<span class="min-w-0 flex-1">
					<span class="block truncate text-label" data-testid="file-name">{file.name}</span>
					<span class="block truncate text-xs text-subtle" data-testid="file-kind">{metaText}</span>
				</span>
			</div>
		{:else}
			<span class="flex h-9 w-9 shrink-0 items-center justify-center rounded-md bg-raised text-muted" title={KIND_LABEL[kind]}>
				<Icon name={KIND_ICON[kind]} size={17} />
			</span>
			<div class="min-w-0 flex-1">
				<p class="truncate text-label" data-testid="file-name">{file.name}</p>
				<p class="truncate text-xs text-subtle" data-testid="file-kind">{metaText}</p>
			</div>
		{/if}
		<div class="flex shrink-0 items-center gap-0.5">
			{#if previewable}
				<button type="button" class="{pill} {showing ? 'bg-hover text-fg' : ''}" data-testid="file-preview" aria-label="Preview {file.name}" aria-pressed={showing} onclick={showPreview}>
					<Icon name="eye" size={14} /><span class="hidden sm:inline">Preview</span>
				</button>
			{/if}
			{#if openable}
				<button type="button" class={pill} data-testid="file-open" aria-label="Open {file.name} in a new tab" onclick={open}>
					<Icon name="external" size={14} /><span class="hidden sm:inline">Open</span>
				</button>
			{/if}
			<a {href} download={file.name} {onclick} data-testid="file-download" class={pill} aria-label="Download {file.name}">
				<Icon name="download" size={14} /><span class="hidden sm:inline">Download</span>
			</a>
			{#if ondelete}
				<button type="button" class="pressable flex h-8 w-8 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-danger" aria-label="Delete {file.name}" onclick={ondelete}>
					<Icon name="trash" size={15} />
				</button>
			{/if}
		</div>
	</div>
</div>
