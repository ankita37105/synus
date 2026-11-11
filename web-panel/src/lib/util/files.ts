// Small helpers for file chips and download cards.
import type { IconName } from '$lib/components/Icon.svelte';

export function fileSize(bytes: number): string {
	if (!Number.isFinite(bytes) || bytes < 0) return '';
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export type FileKind = 'word' | 'pdf' | 'excel' | 'text' | 'web' | 'other';

/** What kind of document this is, from its name and mime type. */
export function fileKind(name: string, mime = ''): FileKind {
	const ext = name.toLowerCase().split('.').pop() ?? '';
	if (ext === 'docx' || ext === 'doc' || /wordprocessingml|msword/.test(mime)) return 'word';
	if (ext === 'pdf' || mime === 'application/pdf') return 'pdf';
	if (ext === 'xlsx' || ext === 'xls' || ext === 'csv' || /spreadsheetml|ms-excel|text\/csv/.test(mime)) return 'excel';
	if (ext === 'html' || ext === 'htm' || mime === 'text/html') return 'web';
	if (['md', 'txt', 'json', 'log'].includes(ext) || mime.startsWith('text/')) return 'text';
	return 'other';
}

export const KIND_LABEL: Record<FileKind, string> = {
	word: 'Word document',
	pdf: 'PDF',
	excel: 'Spreadsheet',
	text: 'Text file',
	web: 'Web page',
	other: 'File'
};
export const KIND_ICON: Record<FileKind, IconName> = {
	word: 'file',
	pdf: 'file',
	excel: 'layers',
	text: 'file',
	web: 'globe',
	other: 'file'
};

/** Save a file from the hub through the current session (used where a plain link cannot reach it). */
export async function saveViaFetch(url: string, name: string, fetchBlob: (u: string) => Promise<Blob>) {
	const blob = await fetchBlob(url);
	const href = URL.createObjectURL(blob);
	const a = document.createElement('a');
	a.href = href;
	a.download = name;
	document.body.appendChild(a);
	a.click();
	a.remove();
	setTimeout(() => URL.revokeObjectURL(href), 10_000);
}
