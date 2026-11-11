import { describe, it, expect, vi } from 'vitest';
import { KIND_ICON, KIND_LABEL, canOpen, fileKind, isImage, mediaUrl, uploadProblem, MAX_UPLOAD } from '$lib/util/files';

describe('file kinds and labels', () => {
	it.each([
		['deck.pptx', 'slides', 'Slides'],
		['report.docx', 'word', 'Word'],
		['data.xlsx', 'excel', 'Excel'],
		['paper.pdf', 'pdf', 'PDF'],
		['rows.csv', 'csv', 'CSV'],
		['README.md', 'markdown', 'Markdown'],
		['cfg.json', 'json', 'JSON'],
		['ci.yml', 'yaml', 'YAML'],
		['feed.xml', 'xml', 'XML'],
		['logo.svg', 'svg', 'SVG'],
		['bundle.zip', 'zip', 'Archive'],
		['song.mp3', 'audio', 'Audio'],
		['clip.mp4', 'video', 'Video'],
		['photo.PNG', 'image', 'Image']
	])('%s is %s', (name, kind, label) => {
		expect(fileKind(name)).toBe(kind);
		expect(KIND_LABEL[fileKind(name)]).toBe(label);
		expect(KIND_ICON[fileKind(name)]).toBeTruthy();
	});
	it('falls back to the mime type when the name has no known extension', () => {
		expect(fileKind('blob', 'application/vnd.openxmlformats-officedocument.presentationml.presentation')).toBe('slides');
		expect(fileKind('blob', 'image/webp')).toBe('image');
		expect(fileKind('blob', 'audio/mpeg')).toBe('audio');
		expect(fileKind('noext')).toBe('other');
	});
	it('images show inline; only PDFs and images can Open', () => {
		expect(isImage('a.jpg')).toBe(true);
		expect(isImage('a.svg')).toBe(true);
		expect(isImage('a.pdf')).toBe(false);
		expect(canOpen('a.pdf')).toBe(true);
		expect(canOpen('a.png')).toBe(true);
		expect(canOpen('a.docx')).toBe(false);
	});
});

describe('upload limits', () => {
	it('rejects files over 20 MB with a friendly message', () => {
		expect(uploadProblem({ name: 'big.mov', size: MAX_UPLOAD + 1 })).toMatch(/big\.mov.*up to 20 MB/);
		expect(uploadProblem({ name: 'ok.png', size: MAX_UPLOAD })).toBeNull();
	});
});

describe('mediaUrl', () => {
	it('retypes the blob so an <img> or tab renders it', async () => {
		const original = URL.createObjectURL;
		const create = vi.fn((_obj: Blob | MediaSource) => 'blob:x');
		URL.createObjectURL = create;
		const url = await mediaUrl('/api/files/f/download', 'application/pdf', async () => new Blob(['x'], { type: 'application/octet-stream' }));
		expect(url).toBe('blob:x');
		expect((create.mock.calls[0]![0] as Blob).type).toBe('application/pdf');
		URL.createObjectURL = original;
	});
});
