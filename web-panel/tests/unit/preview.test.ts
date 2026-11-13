import { describe, it, expect } from 'vitest';
import { PREVIEW_CSP, autoPreview, canPreview, parseCsv, prettyJson, previewKind, sandboxDoc, svgDoc, wrapperDoc } from '$lib/util/preview';

describe('previewKind', () => {
	it('maps files to what the panel can show', () => {
		expect(previewKind('landing.html', 'text/html')).toBe('html');
		expect(previewKind('logo.svg')).toBe('svg');
		expect(previewKind('notes.md')).toBe('markdown');
		expect(previewKind('data.csv')).toBe('csv');
		expect(previewKind('a.json')).toBe('json');
		expect(previewKind('a.yaml')).toBe('code');
		expect(previewKind('main.py', 'application/octet-stream')).toBe('code');
		expect(previewKind('photo.png')).toBe('image');
		expect(previewKind('report.pdf')).toBe('pdf');
		expect(previewKind('report.docx')).toBeNull();
		expect(canPreview('deck.pptx')).toBe(false);
	});
	it('auto-opens only web pages and SVG', () => {
		expect(autoPreview('index.html')).toBe(true);
		expect(autoPreview('logo.svg')).toBe(true);
		expect(autoPreview('notes.md')).toBe(false);
	});
});

describe('sandboxDoc', () => {
	const meta = `<meta http-equiv="Content-Security-Policy" content="${PREVIEW_CSP}">`;
	it('puts the CSP first in an existing <head>', () => {
		const out = sandboxDoc('<!doctype html><html><head><title>x</title><script>1</script></head><body></body></html>');
		expect(out).toContain(`<head>${meta}<title>`);
	});
	it('adds a <head> when there is none', () => {
		expect(sandboxDoc('<html lang="en"><body>hi</body></html>')).toContain(`<html lang="en"><head>${meta}</head><body>`);
		expect(sandboxDoc('<!DOCTYPE html><p>hi</p>').startsWith(`<!DOCTYPE html><head>${meta}`)).toBe(true);
		expect(sandboxDoc('<p>hi</p>')).toContain(meta);
	});
	it('the policy blocks network access but keeps inline code and https media', () => {
		expect(PREVIEW_CSP).toContain("connect-src 'none'");
		expect(PREVIEW_CSP).toContain("default-src 'none'");
		expect(PREVIEW_CSP).toContain("script-src 'unsafe-inline'");
		expect(PREVIEW_CSP).toContain('img-src data: blob: https:');
	});
	it('wraps SVG in a page with the CSP', () => {
		const out = svgDoc('<svg xmlns="http://www.w3.org/2000/svg"></svg>');
		expect(out).toContain(meta);
		expect(out).toContain('<svg xmlns');
	});
	it('the new-tab wrapper keeps the page inside a sandboxed frame', () => {
		const out = wrapperDoc('a "b"', '<script>alert(1)</script>');
		expect(out).toContain('<iframe sandbox="allow-scripts"');
		expect(out).not.toContain('allow-same-origin');
		expect(out).not.toContain('<script>alert');
		expect(out).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
		expect(out).toContain('<title>a &quot;b&quot;</title>');
	});
});

describe('csv and json', () => {
	it('parses quoted fields, escaped quotes, CRLF and TSV', () => {
		expect(parseCsv('a,b\r\n"x, y","he said ""hi"""\n1,2')).toEqual([['a', 'b'], ['x, y', 'he said "hi"'], ['1', '2']]);
		expect(parseCsv('a\tb\n1\t2\n')).toEqual([['a', 'b'], ['1', '2']]);
		expect(parseCsv('a\n1\n2\n3', 2)).toHaveLength(2);
	});
	it('pretty-prints JSON and leaves bad JSON alone', () => {
		expect(prettyJson('{"a":1}')).toBe('{\n  "a": 1\n}');
		expect(prettyJson('{oops')).toBe('{oops');
	});
});
