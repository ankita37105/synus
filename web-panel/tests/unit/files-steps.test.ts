import { describe, it, expect } from 'vitest';
import { fileKind, fileSize } from '$lib/util/files';
import { safeUrl, shortUrl, stepView } from '$lib/util/steps';

describe('files', () => {
	it('sizes read like a person would say them', () => {
		expect(fileSize(0)).toBe('0 B');
		expect(fileSize(1536)).toBe('1.5 KB');
		expect(fileSize(250 * 1024)).toBe('250 KB');
		expect(fileSize(3 * 1024 * 1024)).toBe('3.0 MB');
	});
	it('kind comes from the name first, then the mime type', () => {
		expect(fileKind('report.docx')).toBe('word');
		expect(fileKind('Q3.PDF')).toBe('pdf');
		expect(fileKind('data.xlsx')).toBe('excel');
		expect(fileKind('rows.csv')).toBe('csv');
		expect(fileKind('page.html')).toBe('web');
		expect(fileKind('notes.md')).toBe('markdown');
		expect(fileKind('blob', 'application/pdf')).toBe('pdf');
		expect(fileKind('thing.bin', 'application/octet-stream')).toBe('other');
	});
});

describe('stepView', () => {
	it('web_search reads the query from JSON arguments or plain text', () => {
		const a = stepView({ title: 't', tool: 'web_search', state: 'done', detail: '{"query":"cloud pricing","max_results":5}' });
		expect(a).toMatchObject({ icon: 'search', label: 'Searched the web', sub: 'cloud pricing' });
		const b = stepView({ title: 't', tool: 'web_search', state: 'running', detail: 'cloud pricing' });
		expect(b).toMatchObject({ label: 'Searching the web', sub: 'cloud pricing' });
	});
	it('fetch_url shows host and path and only links http(s)', () => {
		const a = stepView({ title: 't', tool: 'fetch_url', state: 'done', detail: '{"url":"https://example.com/a/b?x=1"}' });
		expect(a).toMatchObject({ label: 'Read', sub: 'example.com/a/b', url: 'https://example.com/a/b?x=1' });
		const bad = stepView({ title: 't', tool: 'fetch_url', state: 'done', detail: '{"url":"javascript:alert(1)"}' });
		expect(bad?.url).toBeUndefined();
		expect(safeUrl('file:///etc/passwd')).toBeNull();
		expect(shortUrl('https://example.com/')).toBe('example.com');
	});
	it('create_file shows the file name', () => {
		const a = stepView({ title: 't', tool: 'create_file', state: 'done', detail: '{"kind":"docx","filename":"report.docx","content":"..."}' });
		expect(a).toMatchObject({ icon: 'file', label: 'Created file', sub: 'report.docx' });
	});
	it('other tools and missing detail fall back', () => {
		expect(stepView({ title: 't', tool: 'terminal', state: 'done', detail: '$ ls' })).toBeNull();
		expect(stepView({ title: 't', tool: 'web_search', state: 'done' })).toMatchObject({ sub: '' });
	});
});
