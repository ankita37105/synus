import { describe, expect, it } from 'vitest';
import type { FileInfo } from '$lib/api/types';
import {
	FOLLOW_SLACK,
	assignImages,
	atBottom,
	classifyStep,
	clock,
	commandLine,
	diffStats,
	editDiff,
	exitCode,
	fileTouches,
	hidesInput,
	isImageInfo,
	makesImage,
	nextFollow,
	nowText,
	prettyJson,
	resultText,
	statusInfo,
	liveText,
	terminalLines,
	touchStat,
	touchedFiles,
	type LiveStep
} from './model';

const step = (over: Partial<LiveStep> & { step_id: string }): LiveStep => ({ title: 't', state: 'done', elapsed_ms: 0, ...over });
const j = (o: unknown) => JSON.stringify(o);

describe('classifyStep', () => {
	it('maps tools to kinds', () => {
		expect(classifyStep({ tool: 'terminal', title: '' })).toBe('command');
		expect(classifyStep({ tool: 'bash', title: '' })).toBe('command');
		expect(classifyStep({ tool: 'execute_code', title: '' })).toBe('code');
		expect(classifyStep({ tool: 'read_file', title: '' })).toBe('file-read');
		expect(classifyStep({ tool: 'write_file', title: '' })).toBe('file-write');
		expect(classifyStep({ tool: 'patch', title: '' })).toBe('file-edit');
		expect(classifyStep({ tool: 'editor', title: '' })).toBe('file-edit');
		expect(classifyStep({ tool: 'web_search', title: '' })).toBe('search');
		expect(classifyStep({ tool: 'fetch_url', title: '' })).toBe('web');
		expect(classifyStep({ tool: 'browser_click', title: '' })).toBe('browser');
		expect(classifyStep({ tool: 'delegate_task', title: '' })).toBe('delegate');
		expect(classifyStep({ tool: 'gmail_send', title: '' })).toBe('connector');
		expect(classifyStep({ tool: 'acme__lookup', title: '' })).toBe('connector');
		expect(classifyStep({ tool: 'browser_vault', title: '' })).toBe('vault');
		expect(classifyStep({ tool: 'browser_take_screenshot', title: '' })).toBe('image');
		expect(classifyStep({ tool: 'plan', title: '' })).toBe('plan');
	});
	it('falls back to the title only without a tool, and to other', () => {
		expect(classifyStep({ title: 'Running the tests' })).toBe('command');
		expect(classifyStep({ title: 'Searching the docs' })).toBe('search');
		expect(classifyStep({ title: 'Thinking' })).toBe('other');
		expect(classifyStep({ tool: 'mystery', title: 'Running x' })).toBe('other');
	});
});

describe('statusInfo and clock', () => {
	it('names the states and says which are still open', () => {
		expect(statusInfo('running')).toMatchObject({ label: 'Running', open: true });
		expect(statusInfo('waiting')).toMatchObject({ label: 'Waiting', tone: 'waiting', open: true });
		expect(statusInfo('done')).toMatchObject({ label: 'Done', open: false });
		expect(statusInfo('failed')).toMatchObject({ label: 'Failed', tone: 'error', open: false });
		expect(statusInfo('stopped').open).toBe(false);
	});
	it('formats a running clock', () => {
		expect(clock(0)).toBe('0:00');
		expect(clock(7_400)).toBe('0:07');
		expect(clock(65_000)).toBe('1:05');
		expect(clock(3_723_000)).toBe('1:02:03');
		expect(clock(-5)).toBe('0:00');
	});
});

describe('live output', () => {
	it('shows what a running command printed so far after the command', () => {
		const l = terminalLines({ detail: j({ command: 'npm install' }), result: undefined, live: 'fetching\nadded 3 packages\n' });
		expect(l).toEqual([
			{ kind: 'cmd', text: 'npm install' },
			{ kind: 'out', text: 'fetching' },
			{ kind: 'out', text: 'added 3 packages' }
		]);
	});
	it('the final result wins over the live text', () => {
		const l = terminalLines({ detail: j({ command: 'npm install' }), result: 'done', live: 'stale' });
		expect(l.filter((x) => x.kind === 'out').map((x) => x.text)).toEqual(['done']);
	});
	it('a carriage return rewrites its line like a terminal', () => {
		expect(liveText('a\r\nprogress 10%\rprogress 90%\rprogress 100%\nnext')).toBe('a\nprogress 100%\nnext');
		expect(liveText('50%\r')).toBe('50%');
		expect(liveText(undefined)).toBe('');
	});
});

describe('terminalLines', () => {
	it('reads JSON arguments as the command and the result as the output', () => {
		const l = terminalLines({ detail: j({ command: 'npm test\nnpm run build' }), result: 'ok\n12 passed\n' });
		expect(l).toEqual([
			{ kind: 'cmd', text: 'npm test' },
			{ kind: 'cmd', text: 'npm run build' },
			{ kind: 'out', text: 'ok' },
			{ kind: 'out', text: '12 passed' }
		]);
	});
	it('reads a cut-short JSON detail', () => {
		const l = terminalLines({ detail: '{"command": "ls -la /var/lo', result: undefined });
		expect(l[0]).toEqual({ kind: 'cmd', text: 'ls -la /var/lo' });
	});
	it('reads plain "$ cmd" transcripts: prompts are commands, the rest output', () => {
		const l = terminalLines({ detail: '$ npm install\nadded 41 packages\n$ npm test\n 12 passed', result: undefined });
		expect(l.map((x) => x.kind)).toEqual(['cmd', 'out', 'cmd', 'out']);
		expect(l[0]!.text).toBe('npm install');
	});
	it('treats plain text without a prompt as the command', () => {
		expect(terminalLines({ detail: 'uname -a', result: undefined })).toEqual([{ kind: 'cmd', text: 'uname -a' }]);
	});
	it('unwraps a JSON result', () => {
		const l = terminalLines({ detail: j({ command: 'x' }), result: j({ output: 'hello', exit_code: 0 }) });
		expect(l.at(-1)).toEqual({ kind: 'out', text: 'hello' });
		expect(resultText(j({ stdout: 'a' }))).toBe('a');
		expect(resultText('plain')).toBe('plain');
		expect(resultText(undefined)).toBe('');
	});
	it('has nothing for no detail and no result', () => {
		expect(terminalLines({ detail: undefined, result: undefined })).toEqual([]);
	});
	it('finds the command line and exit code', () => {
		expect(commandLine({ detail: j({ command: '  ls -la\nwc' }) })).toBe('ls -la');
		expect(exitCode(j({ exit_code: 2 }))).toBe(2);
		expect(exitCode('process exited with code 1')).toBe(1);
		expect(exitCode('all good')).toBeNull();
		expect(exitCode(undefined)).toBeNull();
	});
});

describe('files and diffs', () => {
	it('counts diff lines without headers', () => {
		expect(diffStats('--- a\n+++ b\n@@\n+one\n+two\n-three\n ctx')).toEqual({ added: 2, removed: 1 });
		expect(diffStats('*** Update File: x\n+a\n-b')).toEqual({ added: 1, removed: 1 });
		expect(diffStats('')).toEqual({ added: 0, removed: 0 });
	});
	it('reads a write with content: path, lines, bytes', () => {
		const [t] = fileTouches({ tool: 'write_file', title: '', detail: j({ path: 'src/a.ts', content: 'a\nb\nc\n' }), result: undefined });
		expect(t).toMatchObject({ path: 'src/a.ts', action: 'written', lines: 3, bytes: 6 });
		expect(touchStat(t!)).toBe('3 lines');
	});
	it('reads an edit with old / new strings as a diff', () => {
		const detail = j({ path: 'a.ts', old_string: 'x\ny', new_string: 'z' });
		const [t] = fileTouches({ tool: 'patch', title: '', detail, result: undefined });
		expect(t).toMatchObject({ added: 1, removed: 2 });
		expect(touchStat(t!)).toBe('+1 −2');
		const d = editDiff({ detail })!;
		expect(d.map((l) => l.kind)).toEqual(['del', 'del', 'add']);
	});
	it('reads a V4A patch for paths and counts', () => {
		const patch = '*** Begin Patch\n*** Update File: src/m.ts\n@@\n-old\n+new\n+newer\n*** End Patch';
		const [t] = fileTouches({ tool: 'patch', title: '', detail: j({ patch }), result: undefined });
		expect(t).toMatchObject({ path: 'src/m.ts', action: 'written', added: 2, removed: 1 });
		expect(editDiff({ detail: j({ patch }) })!.some((l) => l.kind === 'meta')).toBe(true);
	});
	it('reads plain "Wrote a (N lines), b (M lines)" text and read steps', () => {
		const out = fileTouches({ tool: 'editor', title: '', detail: 'Wrote src/game.ts (212 lines), src/pieces.ts (64 lines)', result: undefined });
		expect(out.map((t) => [t.path, t.lines])).toEqual([['src/game.ts', 212], ['src/pieces.ts', 64]]);
		const [r] = fileTouches({ tool: 'read_file', title: '', detail: j({ path: '/etc/hosts' }), result: '127.0.0.1 localhost' });
		expect(r).toMatchObject({ path: '/etc/hosts', action: 'read' });
	});
	it('picks a line count from the result when the arguments have none', () => {
		const [t] = fileTouches({ tool: 'write_file', title: '', detail: j({ path: 'a.md' }), result: 'Wrote 40 lines' });
		expect(t!.lines).toBe(40);
	});
	it('has no files for other steps and no diff without a change', () => {
		expect(fileTouches({ tool: 'terminal', title: '', detail: j({ command: 'cat a.txt' }), result: undefined })).toEqual([]);
		expect(editDiff({ detail: j({ path: 'a' }) })).toBeNull();
	});
	it('merges touched files with the hub records; written beats read', () => {
		const steps = [
			step({ step_id: '1', tool: 'read_file', detail: j({ path: 'src/a.ts' }) }),
			step({ step_id: '2', tool: 'write_file', detail: j({ path: 'src/a.ts', content: 'x' }) }),
			step({ step_id: '3', tool: 'read_file', detail: j({ path: 'README.md' }) }),
			step({ step_id: '4', tool: 'write_file', state: 'error', detail: j({ path: 'broken.ts' }) })
		];
		const known: FileInfo[] = [
			{ id: 'f1', name: 'a.ts', mime: 'text/plain', size: 1, created_at: 1 },
			{ id: 'f2', name: 'shot.png', mime: 'image/png', size: 9, created_at: 2 }
		];
		const out = touchedFiles(steps, known, [{ path: 'notes/n.md', action: 'read' }]);
		expect(out.map((f) => f.name)).toEqual(['a.ts', 'shot.png', 'README.md', 'n.md']);
		expect(out[0]).toMatchObject({ action: 'written', info: { id: 'f1' } });
		expect(out.find((f) => f.name === 'broken.ts')).toBeUndefined();
		expect(out.find((f) => f.name === 'shot.png')!.action).toBe('written');
	});
});

describe('images', () => {
	const img = (id: string, at: number): FileInfo => ({ id, name: `${id}.png`, mime: 'image/png', size: 1, created_at: at });
	it('recognises images and the steps that make them', () => {
		expect(isImageInfo({ name: 'a.PNG', mime: '' })).toBe(true);
		expect(isImageInfo({ name: 'a.txt', mime: 'text/plain' })).toBe(false);
		expect(makesImage({ tool: 'browser_vision', title: '' })).toBe(true);
		expect(makesImage({ tool: 'image_generate', title: '' })).toBe(true);
		expect(makesImage({ tool: 'terminal', title: '' })).toBe(false);
	});
	it('puts images under picture steps in order and the rest at the end', () => {
		const steps = [
			step({ step_id: 'a', tool: 'browser_vision' }),
			step({ step_id: 'b', tool: 'terminal' }),
			step({ step_id: 'c', tool: 'image_generate' }),
			step({ step_id: 'd', tool: 'image_generate', state: 'running' })
		];
		const { byStep, rest } = assignImages(steps, [img('i3', 30), img('i1', 10), img('i2', 20)]);
		expect(byStep.a!.map((x) => x.id)).toEqual(['i1']);
		expect(byStep.c!.map((x) => x.id)).toEqual(['i2']);
		expect(byStep.d).toBeUndefined();
		expect(rest.map((x) => x.id)).toEqual(['i3']);
	});
	it('sends every image to the end when no step makes one', () => {
		const { byStep, rest } = assignImages([step({ step_id: 'a', tool: 'terminal' })], [img('i1', 1)]);
		expect(byStep).toEqual({});
		expect(rest).toHaveLength(1);
	});
});

describe('nowText', () => {
	it('names the running step, else the state', () => {
		const steps = [step({ step_id: '1', tool: 'web_search', detail: j({ query: 'tetris' }) }), step({ step_id: '2', state: 'running', tool: 'terminal', detail: j({ command: 'npm test' }) })];
		expect(nowText(steps, 'running')).toBe('Running: npm test');
		expect(nowText([step({ step_id: '1', state: 'running', title: 'Doing a thing' })], 'running')).toBe('Doing a thing');
		expect(nowText(steps.slice(0, 1), 'running')).toBe('Thinking about the next step…');
		expect(nowText([], 'running')).toBe('Starting…');
		expect(nowText(steps, 'waiting')).toBe('Waiting for you');
		expect(nowText(steps, 'done')).toBe('Finished');
		expect(nowText(steps, 'failed')).toBe('Failed');
		expect(nowText(steps, 'stopped')).toBe('Stopped');
	});
});

describe('raw boxes', () => {
	it('indents JSON and leaves other text', () => {
		expect(prettyJson('{"a":1}')).toBe('{\n  "a": 1\n}');
		expect(prettyJson('{"a":1')).toBe('{"a":1');
		expect(prettyJson('plain')).toBe('plain');
	});
	it('never shows the arguments of logins and typed text', () => {
		expect(hidesInput({ tool: 'browser_vault' })).toBe(true);
		expect(hidesInput({ tool: 'browser_type' })).toBe(true);
		expect(hidesInput({ tool: 'terminal' })).toBe(false);
	});
});

describe('auto-follow', () => {
	const m = (scrollTop: number, clientHeight = 400, scrollHeight = 1000) => ({ scrollTop, clientHeight, scrollHeight });
	it('is at the bottom within the slack', () => {
		expect(atBottom(m(600))).toBe(true);
		expect(atBottom(m(600 - FOLLOW_SLACK))).toBe(true);
		expect(atBottom(m(600 - FOLLOW_SLACK - 1))).toBe(false);
	});
	it('stops following when the reader scrolls up', () => {
		expect(nextFollow(true, m(300), 600)).toBe(false);
	});
	it('keeps following when content grows without the reader moving', () => {
		// content grew: scrollTop is unchanged (600) but the bottom moved away
		expect(nextFollow(true, m(600, 400, 1400), 600)).toBe(true);
	});
	it('stays paused until the reader reaches the bottom again', () => {
		expect(nextFollow(false, m(300), 300)).toBe(false);
		expect(nextFollow(false, m(450), 300)).toBe(false); // scrolling down, not there yet
		expect(nextFollow(false, m(590), 450)).toBe(true);
	});
	it('ignores sub-pixel movement', () => {
		expect(nextFollow(true, m(599.5, 400, 1400), 600)).toBe(true);
	});
});
