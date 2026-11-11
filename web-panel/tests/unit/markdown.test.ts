import { describe, it, expect } from 'vitest';
import { renderMarkdown } from '$lib/util/markdown';

/** Render and parse like {@html} would, so we assert on the real DOM, not strings. */
function dom(src: string): HTMLElement {
	const host = document.createElement('div');
	host.innerHTML = renderMarkdown(src);
	return host;
}
const EVENT_ATTR = /^on/i;
function dangerous(host: HTMLElement): string[] {
	const found: string[] = [];
	for (const el of Array.from(host.querySelectorAll('*'))) {
		if (['SCRIPT', 'IFRAME', 'OBJECT', 'EMBED', 'IMG', 'SVG', 'STYLE', 'LINK', 'FORM', 'INPUT'].includes(el.tagName.toUpperCase()))
			found.push(`<${el.tagName.toLowerCase()}>`);
		for (const a of Array.from(el.attributes)) {
			if (EVENT_ATTR.test(a.name)) found.push(`${el.tagName}[${a.name}]`);
			if (/^(href|src|xlink:href|action|formaction)$/i.test(a.name) && /^\s*(javascript|data|vbscript):/i.test(a.value))
				found.push(`${el.tagName}[${a.name}=${a.value}]`);
		}
	}
	return found;
}

describe('renderMarkdown basics', () => {
	it('renders common markup', () => {
		const h = dom('# Title\n\nHello **bold** and *it* and ~~del~~ `code`\n\n- a\n- b\n\n1. x\n2. y\n\n> quote\n\n---');
		expect(h.querySelector('h2')?.textContent).toBe('Title');
		expect(h.querySelector('strong')?.textContent).toBe('bold');
		expect(h.querySelector('em')?.textContent).toBe('it');
		expect(h.querySelector('del')?.textContent).toBe('del');
		expect(h.querySelector('code.md-code')?.textContent).toBe('code');
		expect(h.querySelectorAll('ul li')).toHaveLength(2);
		expect(h.querySelectorAll('ol li')).toHaveLength(2);
		expect(h.querySelector('blockquote')?.textContent).toContain('quote');
		expect(h.querySelector('hr')).not.toBeNull();
	});

	it('renders fenced code literally with a copy hook, tolerating an unclosed fence', () => {
		const h = dom('```ts\nconst a = "<b>x</b>";\n```');
		expect(h.querySelector('pre code')?.textContent).toBe('const a = "<b>x</b>";');
		expect(h.querySelector('b')).toBeNull();
		expect(h.querySelector('button[data-copy]')).not.toBeNull();
		expect(dom('```\nstreaming...').querySelector('pre code')?.textContent).toBe('streaming...');
	});

	it('renders tables', () => {
		const h = dom('| a | b |\n|---|---|\n| 1 | 2 |');
		expect(h.querySelectorAll('th')).toHaveLength(2);
		expect(h.querySelectorAll('td')).toHaveLength(2);
	});

	it('safe links open in a new tab with noopener', () => {
		const a = dom('[ok](https://example.com/a?b=1&c=2)').querySelector('a')!;
		expect(a.getAttribute('href')).toBe('https://example.com/a?b=1&c=2');
		expect(a.getAttribute('target')).toBe('_blank');
		expect(a.getAttribute('rel')).toContain('noopener');
	});
});

describe('renderMarkdown XSS sanitization', () => {
	const payloads: Record<string, string> = {
		'img onerror': '<img src=x onerror=alert(1)>',
		'script tag': '<script>alert(1)</script>',
		'svg onload': '<svg/onload=alert(1)>',
		'iframe': '<iframe src="javascript:alert(1)"></iframe>',
		'inline handler on div': '<div onmouseover="alert(1)">hover</div>',
		'img in heading': '# <img src=x onerror=alert(1)>',
		'img in list': '- <img src=x onerror=alert(1)>',
		'img in table': '| <img src=x onerror=alert(1)> |\n|---|\n| <img src=x onerror=alert(1)> |',
		'img in blockquote': '> <img src=x onerror=alert(1)>',
		'img in link text': '[<img src=x onerror=alert(1)>](https://a.com)',
		'img in bold': '**<img src=x onerror=alert(1)>**',
		'quote breakout in link': '[x](https://a.com/"onmouseover="alert(1))',
		'quote breakout via code in url': '[x](https://a.com/`c`"onmouseover="alert(1))',
		'entity-encoded script': '&lt;script&gt;alert(1)&lt;/script&gt;',
		'nul placeholder spoof': '\u00000\u0000 <img src=x onerror=alert(1)>'
	};

	for (const [name, src] of Object.entries(payloads)) {
		it(`neutralizes: ${name}`, () => {
			const html = renderMarkdown(src);
			const host = document.createElement('div');
			host.innerHTML = html;
			expect(dangerous(host)).toEqual([]);
			// no raw angle brackets from user text survive as markup
			expect(html).not.toMatch(/<img|<script|<svg|<iframe|<div onmouse/i);
		});
	}

	const badLinks = [
		'javascript:alert(1)',
		'JaVaScRiPt:alert(1)',
		' javascript:alert(1)',
		'data:text/html,<script>alert(1)</script>',
		'vbscript:msgbox(1)',
		'java\tscript:alert(1)',
		'&#106;avascript:alert(1)',
		'\u0001javascript:alert(1)'
	];
	for (const url of badLinks) {
		it(`drops the href for link target ${JSON.stringify(url)}`, () => {
			const host = dom(`[click](${url})`);
			expect(host.querySelector('a')).toBeNull();
			expect(dangerous(host)).toEqual([]);
			expect(host.textContent).toContain('click');
		});
	}

	it('allows only http(s), mailto and root-relative link targets', () => {
		expect(dom('[a](mailto:x@y.z)').querySelector('a')?.getAttribute('href')).toBe('mailto:x@y.z');
		expect(dom('[a](/chat)').querySelector('a')?.getAttribute('href')).toBe('/chat');
		expect(dom('[a](ftp://x)').querySelector('a')).toBeNull();
	});

	it('keeps user text inside href as an inert attribute value (no markup injected into URLs)', () => {
		const a = dom('[x](https://a.com/**b**/*c*)').querySelector('a');
		// Emphasis must not be applied inside the generated href attribute.
		expect(a?.getAttribute('href') ?? '').toBe('https://a.com/**b**/*c*');
	});

	it('protocol-relative links must not point off-site (open-redirect / phishing hardening)', () => {
		const a = dom('[x](//evil.example/phish)').querySelector('a');
		expect(a?.getAttribute('href') ?? '').not.toMatch(/^\/\//);
	});
});

describe('markdown link hardening', () => {
	it('still applies emphasis to link text but not the URL', () => {
		const a = dom('[**bold** text](https://a.com/x_y_*z*)').querySelector('a');
		expect(a?.querySelector('strong')?.textContent).toBe('bold');
		expect(a?.getAttribute('href')).toBe('https://a.com/x_y_*z*');
	});
	it('rejects code placeholders smuggled into a URL', () => {
		expect(dom('[x](https://a.com/`b`)').querySelector('a')).toBeNull();
	});
});

describe('renderMarkdown nesting limits', () => {
	it('keeps ordinary nested quotes nested', () => {
		const h = dom('> > > deep thought');
		expect(h.querySelectorAll('blockquote')).toHaveLength(3);
		expect(h.textContent).toContain('deep thought');
	});

	it('survives tens of thousands of ">" on one line (no stack overflow)', () => {
		const src = `${'>'.repeat(50_000)} bottom`;
		const html = renderMarkdown(src);
		const h = document.createElement('div');
		h.innerHTML = html;
		expect(h.textContent).toContain('bottom');
		// nesting stops at a small fixed depth; the rest is flat text
		expect(h.querySelectorAll('blockquote').length).toBeLessThanOrEqual(8);
	});

	it('survives alternating "> " markers', () => {
		const src = `${'> '.repeat(30_000)}end`;
		expect(renderMarkdown(src)).toContain('end');
	});

	it('still escapes HTML past the depth limit', () => {
		const h = dom(`${'>'.repeat(20)} <img src=x onerror=alert(1)> **ok**`);
		expect(h.querySelector('img')).toBeNull();
		expect(h.querySelector('strong')?.textContent).toBe('ok');
	});

	it('falls back to escaped text if rendering ever throws', () => {
		const evil = { replace: () => { throw new Error('boom'); } } as unknown as string;
		const html = renderMarkdown(evil);
		expect(html).toBe('<p>[object Object]</p>');
	});
});
