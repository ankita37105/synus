// What the in-chat preview panel can show, and how HTML/SVG is made safe to render.
//
// HTML and SVG run in <iframe sandbox="allow-scripts" srcdoc=...> WITHOUT allow-same-origin, so the
// page gets an opaque origin and cannot reach the Synus session, cookies or API. A CSP meta tag is
// injected first in <head> so it cannot load or send anything except inline code and https media.
import { fileKind } from './files';

export type PreviewKind = 'html' | 'svg' | 'markdown' | 'csv' | 'json' | 'code' | 'image' | 'pdf';

/** Source files the hub may label as generic text or octet-stream. */
const CODE_EXT = new Set([
	'txt', 'log', 'js', 'mjs', 'cjs', 'ts', 'tsx', 'jsx', 'py', 'go', 'rs', 'java', 'kt', 'c', 'h', 'cpp', 'hpp', 'cs',
	'rb', 'php', 'swift', 'sh', 'bash', 'zsh', 'ps1', 'sql', 'css', 'scss', 'less', 'toml', 'ini', 'env', 'conf',
	'svelte', 'vue', 'lua', 'r', 'dart', 'scala', 'pl', 'dockerfile', 'makefile', 'gradle', 'tex'
]);

/** The preview kind for a file, or null when it can only be downloaded. */
export function previewKind(name: string, mime = ''): PreviewKind | null {
	const k = fileKind(name, mime);
	switch (k) {
		case 'web':
			return 'html';
		case 'svg':
			return 'svg';
		case 'markdown':
			return 'markdown';
		case 'csv':
			return 'csv';
		case 'json':
			return 'json';
		case 'yaml':
		case 'xml':
		case 'text':
			return 'code';
		case 'image':
			return 'image';
		case 'pdf':
			return 'pdf';
	}
	const dot = name.lastIndexOf('.');
	const ext = (dot >= 0 ? name.slice(dot + 1) : name).toLowerCase();
	if (CODE_EXT.has(ext)) return 'code';
	if (/javascript|typescript|x-sh|x-python/.test(mime.toLowerCase())) return 'code';
	return null;
}

export const canPreview = (name: string, mime = ''): boolean => previewKind(name, mime) !== null;

/** Kinds whose source is text (they get a Code tab and Copy). */
export const isTextKind = (k: PreviewKind | null): boolean => !!k && k !== 'image' && k !== 'pdf';

/** Opened automatically when the agent creates one during a run you are watching. */
export const autoPreview = (name: string, mime = ''): boolean => {
	const k = previewKind(name, mime);
	return k === 'html' || k === 'svg';
};

export const PREVIEW_CSP =
	"default-src 'none'; img-src data: blob: https:; style-src 'unsafe-inline' https:; font-src data: https:; " +
	"script-src 'unsafe-inline'; media-src data: https:; connect-src 'none'";

const CSP_META = `<meta http-equiv="Content-Security-Policy" content="${PREVIEW_CSP}">`;

/** A full HTML document with the preview CSP as the first thing in <head>. */
export function sandboxDoc(html: string): string {
	const src = html.replace(/^\uFEFF/, '');
	const head = /<head(\s[^>]*)?>/i.exec(src);
	if (head) {
		const at = head.index + head[0].length;
		return src.slice(0, at) + CSP_META + src.slice(at);
	}
	const root = /<html(\s[^>]*)?>/i.exec(src);
	if (root) {
		const at = root.index + root[0].length;
		return src.slice(0, at) + `<head>${CSP_META}</head>` + src.slice(at);
	}
	const doctype = /^\s*<!doctype[^>]*>/i.exec(src);
	if (doctype) {
		const at = doctype.index + doctype[0].length;
		return src.slice(0, at) + `<head>${CSP_META}</head>` + src.slice(at);
	}
	return `<!doctype html><head>${CSP_META}<meta charset="utf-8"></head>` + src;
}

/** An SVG centred on an empty page, ready for the sandboxed frame. */
export function svgDoc(svg: string): string {
	return sandboxDoc(
		'<!doctype html><html><head><meta charset="utf-8"><style>html,body{margin:0;height:100%}' +
			'body{display:flex;align-items:center;justify-content:center;background:#fff}' +
			'svg{max-width:100%;max-height:100%;height:auto}</style></head><body>' +
			svg +
			'</body></html>'
	);
}

const attr = (s: string) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');

/**
 * A page of our own for "Open in new tab": the untrusted document still runs inside a sandboxed
 * frame (a blob: URL would otherwise give it the Synus origin).
 */
export function wrapperDoc(title: string, doc: string): string {
	return (
		`<!doctype html><html><head><meta charset="utf-8"><title>${attr(title)}</title>` +
		'<style>html,body{margin:0;height:100%;background:#fff}iframe{border:0;width:100%;height:100%;display:block}</style>' +
		`</head><body><iframe sandbox="allow-scripts" title="${attr(title)}" srcdoc="${attr(doc)}"></iframe></body></html>`
	);
}

/** Pretty-print JSON; the original text when it does not parse. */
export function prettyJson(text: string): string {
	try {
		return JSON.stringify(JSON.parse(text), null, 2);
	} catch {
		return text;
	}
}

/** A small RFC 4180 CSV/TSV parser (quoted fields, escaped quotes, CRLF). */
export function parseCsv(text: string, maxRows = 500): string[][] {
	const src = text.replace(/^\uFEFF/, '');
	const firstLine = src.slice(0, src.indexOf('\n') >= 0 ? src.indexOf('\n') : src.length);
	const sep = (firstLine.match(/\t/g)?.length ?? 0) > (firstLine.match(/,/g)?.length ?? 0) ? '\t' : ',';
	const rows: string[][] = [];
	let row: string[] = [];
	let field = '';
	let quoted = false;
	for (let i = 0; i < src.length; i++) {
		const c = src[i]!;
		if (quoted) {
			if (c === '"') {
				if (src[i + 1] === '"') {
					field += '"';
					i++;
				} else quoted = false;
			} else field += c;
			continue;
		}
		if (c === '"' && field === '') quoted = true;
		else if (c === sep) {
			row.push(field);
			field = '';
		} else if (c === '\n' || c === '\r') {
			if (c === '\r' && src[i + 1] === '\n') i++;
			row.push(field);
			field = '';
			rows.push(row);
			row = [];
			if (rows.length >= maxRows) return rows;
		} else field += c;
	}
	if (field !== '' || row.length) {
		row.push(field);
		rows.push(row);
	}
	return rows;
}
