// Small helpers for file chips and download cards.
import type { IconName } from '$lib/components/Icon.svelte';

export function fileSize(bytes: number): string {
	if (!Number.isFinite(bytes) || bytes < 0) return '';
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export type FileKind =
	| 'image' | 'slides' | 'word' | 'excel' | 'pdf' | 'csv' | 'markdown' | 'json' | 'yaml' | 'xml' | 'svg'
	| 'zip' | 'audio' | 'video' | 'text' | 'web' | 'other';

const EXT: Record<string, FileKind> = {
	pptx: 'slides', ppt: 'slides', docx: 'word', doc: 'word', xlsx: 'excel', xls: 'excel', pdf: 'pdf', csv: 'csv', tsv: 'csv',
	md: 'markdown', markdown: 'markdown', json: 'json', yaml: 'yaml', yml: 'yaml', xml: 'xml', svg: 'svg',
	zip: 'zip', tar: 'zip', gz: 'zip', '7z': 'zip', png: 'image', jpg: 'image', jpeg: 'image', gif: 'image', webp: 'image',
	avif: 'image', bmp: 'image', mp3: 'audio', wav: 'audio', m4a: 'audio', ogg: 'audio', flac: 'audio',
	mp4: 'video', mov: 'video', webm: 'video', mkv: 'video', html: 'web', htm: 'web', txt: 'text', log: 'text'
};

/** What kind of document this is, from its name and mime type. */
export function fileKind(name: string, mime = ''): FileKind {
	const dot = name.lastIndexOf('.');
	const ext = dot >= 0 ? name.slice(dot + 1).toLowerCase() : '';
	const byExt = EXT[ext];
	if (byExt) return byExt;
	const m = mime.toLowerCase();
	if (/presentationml|ms-powerpoint/.test(m)) return 'slides';
	if (/wordprocessingml|msword/.test(m)) return 'word';
	if (/spreadsheetml|ms-excel/.test(m)) return 'excel';
	if (m === 'application/pdf') return 'pdf';
	if (m === 'text/csv') return 'csv';
	if (m === 'text/markdown') return 'markdown';
	if (m === 'application/json') return 'json';
	if (/yaml/.test(m)) return 'yaml';
	if (m === 'image/svg+xml') return 'svg';
	if (/xml/.test(m)) return 'xml';
	if (/zip|x-tar|gzip/.test(m)) return 'zip';
	if (m.startsWith('image/')) return 'image';
	if (m.startsWith('audio/')) return 'audio';
	if (m.startsWith('video/')) return 'video';
	if (m === 'text/html') return 'web';
	if (m.startsWith('text/')) return 'text';
	return 'other';
}

export const KIND_LABEL: Record<FileKind, string> = {
	image: 'Image', slides: 'Slides', word: 'Word', excel: 'Excel', pdf: 'PDF', csv: 'CSV', markdown: 'Markdown',
	json: 'JSON', yaml: 'YAML', xml: 'XML', svg: 'SVG', zip: 'Archive', audio: 'Audio', video: 'Video',
	text: 'Text file', web: 'Web page', other: 'File'
};
export const KIND_ICON: Record<FileKind, IconName> = {
	image: 'image', slides: 'slides', word: 'file', excel: 'table', pdf: 'file', csv: 'table', markdown: 'file',
	json: 'code', yaml: 'code', xml: 'code', svg: 'image', zip: 'archive', audio: 'audio', video: 'video',
	text: 'file', web: 'globe', other: 'file'
};

/** Shown as an inline thumbnail (SVG is drawn by an <img>, which never runs its scripts). */
export const isImage = (name: string, mime = ''): boolean => {
	const k = fileKind(name, mime);
	return k === 'image' || k === 'svg';
};
/** Can open in a browser tab next to Download. */
export const canOpen = (name: string, mime = ''): boolean => isImage(name, mime) || fileKind(name, mime) === 'pdf';

export const MAX_UPLOAD = 20 * 1024 * 1024;
/** A friendly reason this file cannot be attached, or null when it is fine. */
export function uploadProblem(f: { name: string; size: number }): string | null {
	if (f.size > MAX_UPLOAD) return `${f.name} is ${fileSize(f.size)}. Files can be up to 20 MB.`;
	return null;
}

/** A blob URL tied to the right mime type so an <img> or tab renders it (the hub may send a generic one). */
export async function mediaUrl(path: string, mime: string, fetchBlob: (u: string) => Promise<Blob>): Promise<string> {
	let blob = await fetchBlob(path);
	if (mime && blob.type !== mime) blob = new Blob([blob], { type: mime });
	return URL.createObjectURL(blob);
}

/** Open a file from the hub in a new tab through the current session. */
export async function openViaFetch(url: string, mime: string, fetchBlob: (u: string) => Promise<Blob>) {
	const href = await mediaUrl(url, mime, fetchBlob);
	const a = document.createElement('a');
	a.href = href;
	a.target = '_blank';
	a.rel = 'noopener noreferrer';
	document.body.appendChild(a);
	a.click();
	a.remove();
	setTimeout(() => URL.revokeObjectURL(href), 60_000);
}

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
