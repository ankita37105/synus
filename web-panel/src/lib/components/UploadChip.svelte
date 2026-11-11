<script lang="ts">
	// A file waiting to be sent (or being uploaded): a small thumbnail for images, name, size,
	// a progress state and a remove button. The composer renders one per attachment.
	import { fileSize, isImage } from '$lib/util/files';
	import Icon from './Icon.svelte';

	interface Props {
		file: File;
		/** ready = waiting to send, uploading = in flight (progress 0..1 when known), error = failed */
		status?: 'ready' | 'uploading' | 'done' | 'error';
		progress?: number | null;
		onremove?: () => void;
	}
	let { file, status = 'ready', progress = null, onremove }: Props = $props();

	let thumb = $state('');
	$effect(() => {
		if (!isImage(file.name, file.type)) {
			thumb = '';
			return;
		}
		const url = URL.createObjectURL(file);
		thumb = url;
		return () => URL.revokeObjectURL(url);
	});
	const pct = $derived(progress == null ? null : Math.round(Math.min(1, Math.max(0, progress)) * 100));
</script>

<span
	class="inline-flex max-w-full items-center gap-1.5 rounded-full border bg-raised py-0.5 pl-1.5 pr-1 text-sm {status === 'error' ? 'border-danger text-danger' : 'border-border'}"
	data-testid="attachment-chip"
	data-status={status}
	aria-busy={status === 'uploading'}
>
	{#if thumb}
		<img src={thumb} alt="" class="h-5 w-5 shrink-0 rounded-full object-cover" data-testid="attachment-thumb" />
	{:else}
		<Icon name="file" size={13} class="ml-1 shrink-0 text-subtle" />
	{/if}
	<span class="truncate">{file.name}</span>
	<span class="shrink-0 text-xs text-subtle">
		{#if status === 'uploading'}Uploading{pct == null ? '…' : ` ${pct}%`}{:else if status === 'error'}Failed{:else if status === 'done'}Sent{:else}{fileSize(file.size)}{/if}
	</span>
	{#if status === 'uploading'}
		<span class="h-1 w-10 shrink-0 overflow-hidden rounded-full bg-border" role="progressbar" aria-label="Uploading {file.name}" aria-valuemin="0" aria-valuemax="100" aria-valuenow={pct ?? undefined}>
			<span class="block h-full bg-accent {pct == null ? 'w-1/2 animate-pulse' : ''}" style:width={pct == null ? undefined : `${pct}%`}></span>
		</span>
	{/if}
	{#if onremove}
		<button type="button" class="pressable flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg" aria-label="Remove {file.name}" onclick={onremove}><Icon name="x" size={12} /></button>
	{/if}
</span>
