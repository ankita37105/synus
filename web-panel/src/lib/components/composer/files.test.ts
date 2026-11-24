import { describe, expect, it } from 'vitest';
import { filesFromTransfer, hasFiles, nameFor, pasteFiles, pasteHasText, splitUploadable } from './files';

const at = new Date(2026, 10, 24, 14, 12, 3);
const file = (name: string, type = '', size = 3) => new File([new Uint8Array(size)], name, { type });
const item = (f: File) => ({ kind: 'file', type: f.type, getAsFile: () => f });
const textItem = { kind: 'string', type: 'text/plain', getAsFile: () => null };

describe('hasFiles', () => {
	it('reads the drag types', () => {
		expect(hasFiles({ types: ['Files'] })).toBe(true);
		expect(hasFiles({ types: ['text/plain', 'text/uri-list'] })).toBe(false);
		expect(hasFiles(null)).toBe(false);
	});
});

describe('filesFromTransfer', () => {
	it('takes file items and skips strings', () => {
		const a = file('a.txt');
		expect(filesFromTransfer({ items: [textItem, item(a)] })).toEqual([a]);
	});
	it('falls back to .files', () => {
		const a = file('a.pdf');
		expect(filesFromTransfer({ items: [textItem], files: [a] })).toEqual([a]);
		expect(filesFromTransfer(null)).toEqual([]);
	});
});

describe('pasteFiles', () => {
	it('renames a pasted screenshot and keeps real names', () => {
		const shot = file('image.png', 'image/png');
		const doc = file('report.pdf', 'application/pdf');
		const out = pasteFiles({ clipboardData: { items: [item(shot), item(doc)], types: ['Files'] } as unknown as DataTransfer }, at);
		expect(out.map((f) => f.name)).toEqual(['pasted-2026-11-24-141203.png', 'report.pdf']);
		expect(out[0].type).toBe('image/png');
		expect(out[0].size).toBe(3);
	});
	it('numbers several pasted images', () => {
		const out = pasteFiles({ clipboardData: { items: [item(file('', 'image/jpeg')), item(file('image.png', 'image/png'))] } as unknown as DataTransfer }, at);
		expect(out.map((f) => f.name)).toEqual(['pasted-2026-11-24-141203.jpg', 'pasted-2026-11-24-141203-2.png']);
	});
	it('returns nothing for a text paste', () => {
		const e = { clipboardData: { items: [textItem], types: ['text/plain'], files: [] } as unknown as DataTransfer };
		expect(pasteFiles(e)).toEqual([]);
		expect(pasteHasText(e)).toBe(true);
		expect(pasteFiles({ clipboardData: null })).toEqual([]);
	});
	it('nameFor leaves named files alone', () => {
		const f = file('notes.md');
		expect(nameFor(f, at)).toBe(f);
	});
});

describe('splitUploadable', () => {
	it('keeps small files and explains big ones', () => {
		const small = file('a.txt');
		const big = { name: 'huge.zip', size: 21 * 1024 * 1024 } as File;
		const r = splitUploadable([small, big]);
		expect(r.ok).toEqual([small]);
		expect(r.problems).toHaveLength(1);
		expect(r.problems[0]).toContain('huge.zip');
	});
});
