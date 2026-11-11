// @vitest-environment node
//
// renderMarkdown is run inside a vm with a hard timeout, because the bug these tests
// guard against is an infinite loop (which would otherwise hang/OOM the test worker).
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { transformSync } from 'esbuild';
import { describe, it, expect } from 'vitest';

const source = fs.readFileSync(path.resolve(__dirname, '../../src/lib/util/markdown.ts'), 'utf8');
const js = transformSync(source, { loader: 'ts' }).code.replace('export function', 'function');

function renderWithTimeout(src: string, ms = 1500): string {
	return vm.runInNewContext(`${js}\n;renderMarkdown(src)`, { src }, { timeout: ms }) as string;
}

describe('renderMarkdown terminates', () => {
	it('closed fence with a plain language tag', () => {
		expect(renderWithTimeout('```js\nok\n```')).toContain('md-codeblock');
	});

	it('plain paragraphs, lists and tables terminate', () => {
		for (const s of ['a', '- ', '#', '# ', '> ', '|', '| a |\n|--|', '---', '1) x', '`', '[', '```'])
			expect(() => renderWithTimeout(s)).not.toThrow();
	});

	// Regression: fence lines with unusual info strings used to loop forever.
	it('does not hang on a fence line with a non-word info string', () => {
		renderWithTimeout('```js title="x"\nfoo\n```');
	});
	it('does not hang on ```c++ extra words', () => {
		expect(renderWithTimeout('```c++ extra words')).toContain('c++');
	});
	it('does not hang on a fence line carrying HTML', () => {
		expect(renderWithTimeout('```<img src=x onerror=alert(1)>')).not.toContain('<img');
	});
});
