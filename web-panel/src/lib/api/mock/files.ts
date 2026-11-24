// Mock files: upload (20 MB per file, 500 MB quota), list, download and delete. Contents live in
// memory (fileData in ./state.ts) and only metadata is persisted, so a reload loses the bytes.
import { S, save, rid, json, fail, strip, mine, fileData, type Owned } from './state';
import { route } from './router';
import type { FileInfo } from '../types';

/** A small generated PNG (a gradient) that stands in for image files whose bytes the mock does not hold. */
export async function mockPng(): Promise<Blob> {
	if (typeof document !== 'undefined') {
		const c = document.createElement('canvas');
		c.width = 480;
		c.height = 300;
		const g = c.getContext('2d');
		if (g) {
			const grad = g.createLinearGradient(0, 0, 480, 300);
			grad.addColorStop(0, '#6d5efc');
			grad.addColorStop(1, '#34d3a1');
			g.fillStyle = grad;
			g.fillRect(0, 0, 480, 300);
			const out = await new Promise<Blob | null>((res) => c.toBlob(res, 'image/png'));
			if (out) return out;
		}
	}
	// 1x1 PNG when there is no canvas
	const bin = atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==');
	return new Blob([Uint8Array.from(bin, (ch) => ch.charCodeAt(0))], { type: 'image/png' });
}
const FILE_MAX = 20 * 1024 * 1024;
const FILE_QUOTA = 500 * 1024 * 1024;

/** GET/POST /api/files, GET /api/files/{id}/download, DELETE /api/files/{id} */
export function registerFileRoutes() {
	route('GET', '/api/files', true, ({ uid, q }) => {
		const tid = q.get('thread_id');
		return json(200, { files: mine(S.files, uid).filter((f) => !tid || f.thread_id === tid).map(strip) });
	});
	route('POST', '/api/files', true, ({ uid, form }) => {
		const f = form?.get('file');
		if (!(f instanceof File)) return fail(400, 'invalid_request', 'Attach a file.');
		if (f.size > FILE_MAX) return fail(413, 'file_too_large', 'Files can be up to 20 MB.');
		const used = mine(S.files, uid).reduce((n, x) => n + x.size, 0);
		if (used + f.size > FILE_QUOTA) return fail(413, 'quota_exceeded', 'You have used all of your file storage.');
		const threadId = form?.get('thread_id');
		const file: Owned<FileInfo> = {
			id: rid('fil'), user_id: uid, name: f.name || 'file', mime: f.type || 'application/octet-stream', size: f.size,
			created_at: new Date().toISOString(), ...(typeof threadId === 'string' && threadId ? { thread_id: threadId } : {})
		};
		fileData.set(file.id, f);
		S.files.push(file);
		save();
		return json(201, { file: strip(file) });
	});
	route('GET', '/api/files/([^/]+)/download', true, async ({ uid, m }) => {
		const f = S.files.find((x) => x.id === m[1] && x.user_id === uid);
		if (!f) return fail(404, 'not_found', 'File not found.');
		const isImg = /^image\/(png|jpeg|gif|webp)/.test(f.mime) || /\.(png|jpe?g|gif|webp)$/i.test(f.name);
		const blob = fileData.get(f.id) ?? (isImg ? await mockPng() : null) ?? new Blob(['(The mock server keeps file contents in memory only, so this was lost on reload.)'], { type: 'text/plain' });
		return new Response(blob, {
			status: 200,
			headers: { 'Content-Type': f.mime, 'Content-Disposition': `attachment; filename="${f.name.replace(/"/g, '')}"` }
		});
	});
	route('DELETE', '/api/files/([^/]+)', true, ({ uid, m }) => {
		if (!S.files.some((x) => x.id === m[1] && x.user_id === uid)) return fail(404, 'not_found', 'File not found.');
		S.files = S.files.filter((x) => x.id !== m[1]);
		fileData.delete(m[1] as string);
		save();
		return json(204);
	});
}
