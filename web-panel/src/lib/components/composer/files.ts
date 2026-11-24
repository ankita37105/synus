// Files that arrive by paste or drag-and-drop, for the composer.
import { uploadProblem } from '$lib/util/files';

/** The parts of DataTransfer we read (so tests can pass a plain object). */
export interface TransferLike {
	types?: ReadonlyArray<string> | DOMStringList;
	items?: ArrayLike<{ kind: string; type: string; getAsFile(): File | null }> | null;
	files?: ArrayLike<File> | null;
}

/** Does this drag carry files (not just text or a link)? Works during dragenter, before drop. */
export function hasFiles(dt: TransferLike | null | undefined): boolean {
	if (!dt?.types) return false;
	const types = Array.from(dt.types as ArrayLike<string>);
	return types.includes('Files');
}

const EXT_BY_MIME: Record<string, string> = {
	'image/png': 'png',
	'image/jpeg': 'jpg',
	'image/gif': 'gif',
	'image/webp': 'webp',
	'image/avif': 'avif',
	'image/bmp': 'bmp',
	'image/svg+xml': 'svg',
	'text/plain': 'txt'
};

/**
 * A screenshot pasted from the clipboard arrives as "image.png" (or with no name): give it a
 * readable, unique name like "pasted-2026-11-24-141203.png". Real file names are kept.
 */
export function nameFor(f: File, at: Date = new Date(), n = 0): File {
	const generic = !f.name || /^image\.(png|jpe?g|gif|webp|bmp|avif)$/i.test(f.name);
	if (!generic) return f;
	const p = (x: number) => String(x).padStart(2, '0');
	const stamp = `${at.getFullYear()}-${p(at.getMonth() + 1)}-${p(at.getDate())}-${p(at.getHours())}${p(at.getMinutes())}${p(at.getSeconds())}`;
	const ext = EXT_BY_MIME[f.type] ?? (f.name.split('.').pop() || 'bin');
	return new File([f], `pasted-${stamp}${n ? `-${n + 1}` : ''}.${ext}`, { type: f.type, lastModified: f.lastModified });
}

/** Every file in a DataTransfer (items first, then .files when items gave none). */
export function filesFromTransfer(dt: TransferLike | null | undefined): File[] {
	if (!dt) return [];
	const out: File[] = [];
	if (dt.items) {
		for (const it of Array.from(dt.items)) {
			if (it.kind !== 'file') continue;
			const f = it.getAsFile();
			if (f) out.push(f);
		}
	}
	if (!out.length && dt.files) out.push(...Array.from(dt.files));
	return out;
}

/**
 * Images and files pasted into the composer. Plain text pastes return [] so the textarea handles
 * them as usual; call e.preventDefault() only when this returns files and the clipboard has no text.
 */
export function pasteFiles(e: Pick<ClipboardEvent, 'clipboardData'>, at: Date = new Date()): File[] {
	return filesFromTransfer(e.clipboardData as TransferLike | null).map((f, i) => nameFor(f, at, i));
}

/** Does the clipboard also carry text (then a paste should insert it too)? */
export function pasteHasText(e: Pick<ClipboardEvent, 'clipboardData'>): boolean {
	const types = e.clipboardData?.types ? Array.from(e.clipboardData.types as ArrayLike<string>) : [];
	return types.includes('text/plain');
}

/** Split files into ones we can upload and messages for the rest (too big, today). */
export function splitUploadable(files: File[]): { ok: File[]; problems: string[] } {
	const ok: File[] = [];
	const problems: string[] = [];
	for (const f of files) {
		const p = uploadProblem(f);
		if (p) problems.push(p);
		else ok.push(f);
	}
	return { ok, problems };
}
