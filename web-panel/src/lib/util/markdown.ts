// Small, safe Markdown renderer. Every piece of text is HTML-escaped before any
// markup is added, so the result is safe to inject with {@html}. Supports
// headings, paragraphs, bold/italic/strike, inline code, fenced code blocks
// (with a copy button hook), lists, blockquotes, rules, links and simple tables.

const esc = (s: string) =>
	s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

function safeHref(url: string): string | null {
	const u = url.trim();
	// Single leading "/" only: "//host" is protocol-relative (off-site) and rejected.
	return /^(https?:\/\/|mailto:|\/(?!\/))/i.test(u) ? u : null;
}

function inline(input: string): string {
	// \u0000-\u0002 are our placeholders; never let user text forge them.
	const raw = input.replace(/[\u0000-\u0002]/g, '');
	// Pull out inline code first so its contents stay literal.
	const codes: string[] = [];
	let s = raw.replace(/`([^`\n]+)`/g, (_m, c: string) => {
		codes.push(`<code class="md-code">${esc(c)}</code>`);
		return `\u0000${codes.length - 1}\u0000`;
	});
	s = esc(s);
	// Links next: the opening tag (with its href) is parked behind a placeholder so the
	// emphasis passes below can never touch the URL. Link text itself still gets emphasis.
	const anchors: string[] = [];
	s = s.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_m, text: string, url: string) => {
		const href = url.includes('\u0000') ? null : safeHref(url.replace(/&amp;/g, '&'));
		if (!href) return text;
		anchors.push(`<a href="${esc(href)}" target="_blank" rel="noopener noreferrer">`);
		return `\u0001${anchors.length - 1}\u0001${text}\u0002`;
	});
	s = s.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
	s = s.replace(/(^|[^*\w])\*([^*\n]+)\*(?!\w)/g, '$1<em>$2</em>');
	s = s.replace(/~~([^~\n]+)~~/g, '<del>$1</del>');
	s = s.replace(/\u0001(\d+)\u0001/g, (_m, i: string) => anchors[Number(i)] ?? '');
	s = s.replace(/\u0002/g, '</a>');
	return s.replace(/\u0000(\d+)\u0000/g, (_m, i: string) => codes[Number(i)] ?? '');
}

function codeBlock(lang: string, body: string): string {
	const label = lang ? esc(lang) : 'text';
	return (
		`<div class="md-codeblock"><div class="md-codebar"><span>${label}</span>` +
		`<button type="button" data-copy aria-label="Copy code">Copy</button></div>` +
		`<pre><code>${esc(body)}</code></pre></div>`
	);
}

/** Blockquotes nest this deep at most; anything beyond is rendered flat (no more recursion). */
const MAX_QUOTE_DEPTH = 6;

/** Never throws: agent output must not be able to break the chat view. */
export function renderMarkdown(src: string): string {
	try {
		return render(src, 0);
	} catch {
		return `<p>${esc(String(src)).replace(/\n/g, '<br />')}</p>`;
	}
}

function render(src: string, depth: number): string {
	const lines = src.replace(/\r\n/g, '\n').split('\n');
	const out: string[] = [];
	let i = 0;
	while (i < lines.length) {
		const line = lines[i] ?? '';

		// Any line starting with ``` opens a fence; the language is the first word-ish token of
		// the info string (anything else on the line is ignored, never rendered unescaped).
		const fence = line.match(/^\s*```(.*)$/);
		if (fence) {
			const lang = (fence[1] ?? '').trim().match(/^[\w+-]+/)?.[0] ?? '';
			const body: string[] = [];
			i++;
			while (i < lines.length && !/^\s*```\s*$/.test(lines[i] ?? '')) body.push(lines[i++] ?? '');
			i++; // closing fence (or EOF while streaming)
			out.push(codeBlock(lang, body.join('\n')));
			continue;
		}
		if (!line.trim()) {
			i++;
			continue;
		}
		const h = line.match(/^(#{1,4})\s+(.*)$/);
		if (h) {
			const level = Math.min(4, (h[1] ?? '#').length + 1);
			out.push(`<h${level}>${inline(h[2] ?? '')}</h${level}>`);
			i++;
			continue;
		}
		if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) {
			out.push('<hr />');
			i++;
			continue;
		}
		if (/^\s*>/.test(line)) {
			const q: string[] = [];
			while (i < lines.length && /^\s*>/.test(lines[i] ?? '')) q.push((lines[i++] ?? '').replace(/^\s*>\s?/, ''));
			if (depth >= MAX_QUOTE_DEPTH) {
				// too deep: drop the remaining ">" markers and show the text flat
				const flat = q.map((l) => l.replace(/^(?:\s*>)+\s?/, '')).join('\n');
				out.push(`<blockquote>${flat.trim() ? `<p>${flat.split('\n').map(inline).join('<br />')}</p>` : ''}</blockquote>`);
			} else {
				out.push(`<blockquote>${render(q.join('\n'), depth + 1)}</blockquote>`);
			}
			continue;
		}
		const ul = /^\s*[-*+]\s+/;
		const ol = /^\s*\d+[.)]\s+/;
		if (ul.test(line) || ol.test(line)) {
			const ordered = ol.test(line);
			const re = ordered ? ol : ul;
			const items: string[] = [];
			while (i < lines.length && re.test(lines[i] ?? '')) {
				items.push(inline((lines[i++] ?? '').replace(re, '')));
			}
			const tag = ordered ? 'ol' : 'ul';
			out.push(`<${tag}>${items.map((x) => `<li>${x}</li>`).join('')}</${tag}>`);
			continue;
		}
		// table: header row, separator row, body rows
		if (line.includes('|') && /^\s*\|?\s*:?-{2,}/.test(lines[i + 1] ?? '')) {
			const cells = (l: string) =>
				l
					.trim()
					.replace(/^\||\|$/g, '')
					.split('|')
					.map((c) => inline(c.trim()));
			const head = cells(line);
			i += 2;
			const rows: string[][] = [];
			while (i < lines.length && (lines[i] ?? '').includes('|') && (lines[i] ?? '').trim()) {
				rows.push(cells(lines[i++] ?? ''));
			}
			out.push(
				`<div class="md-table"><table><thead><tr>${head.map((c) => `<th>${c}</th>`).join('')}</tr></thead><tbody>${rows
					.map((r) => `<tr>${r.map((c) => `<td>${c}</td>`).join('')}</tr>`)
					.join('')}</tbody></table></div>`
			);
			continue;
		}
		// paragraph
		const para: string[] = [];
		while (
			i < lines.length &&
			(lines[i] ?? '').trim() &&
			!/^\s*(```|#{1,4}\s|>|[-*+]\s|\d+[.)]\s)/.test(lines[i] ?? '')
		) {
			para.push(lines[i++] ?? '');
		}
		if (para.length === 0) {
			// Defensive: always make progress so no input can loop forever.
			para.push(lines[i++] ?? '');
		}
		out.push(`<p>${para.map(inline).join('<br />')}</p>`);
	}
	return out.join('\n');
}
