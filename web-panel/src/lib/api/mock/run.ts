// Scripted runs on a server (the mock "agent loop"): keyword-picked approval / clarify flows, the
// Gmail connector flow, the default Tetris build with cross-server delegation, subagents, an
// nginx publish approval and answers to messages sent mid-run. Cloud runs are in ./cloudRun.ts.
import { runAgentsDemo } from './agents';
import { S, save, sleep, rid, emit, strip, ctxs, inboxes, svc, fileData, type Ctx, type Owned } from './state';
import { mockPng } from './files';
import type { FileInfo, Message, Task } from '../types';

/** Like the hub's loop draining its inbox: answer every message that arrived during the run. */
export async function answerInbox(uid: string, task: Owned<Task>, ctx: Ctx): Promise<boolean> {
	const tid = task.thread_id;
	for (;;) {
		const box = inboxes.get(task.id) ?? [];
		const next = box.shift();
		if (next === undefined) break;
		const reply = `Got your follow-up: "${next.slice(0, 80)}". I took it into account in this task.`;
		const mid = rid('msg');
		const chunks = reply.match(/\S+\s*/g) ?? [reply];
		for (let i = 0; i < chunks.length; i += 3) {
			if (!(await wait(ctx, 30))) return false;
			emit(uid, 'delta', { task_id: task.id, message_id: mid, text: chunks.slice(i, i + 3).join('') }, tid);
		}
		const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
		S.messages.push(msg);
		save();
		emit(uid, 'message', strip(msg), tid);
	}
	inboxes.delete(task.id);
	return true;
}

/** A file the agent made: stored like an upload and announced with a `file` event (images show in the live view). */
function emitFile(uid: string, task: Owned<Task>, name: string, mime: string, data: string | Blob): void {
	const blob = typeof data === 'string' ? new Blob([data], { type: mime }) : data;
	const file: Owned<FileInfo> = {
		id: rid('fil'), user_id: uid, name, mime, size: blob.size,
		created_at: new Date().toISOString(), task_id: task.id, thread_id: task.thread_id
	};
	fileData.set(file.id, blob);
	S.files.push(file);
	save();
	emit(uid, 'file', { task_id: task.id, file: strip(file) }, task.thread_id);
}

const PIECES_TS = `export type Cell = 0 | 1;
export interface Piece { name: string; cells: Cell[][] }

export const PIECES: Piece[] = [
  { name: 'I', cells: [[1, 1, 1, 1]] },
  { name: 'O', cells: [[1, 1], [1, 1]] },
  { name: 'T', cells: [[0, 1, 0], [1, 1, 1]] },
  { name: 'S', cells: [[0, 1, 1], [1, 1, 0]] },
  { name: 'Z', cells: [[1, 1, 0], [0, 1, 1]] },
  { name: 'J', cells: [[1, 0, 0], [1, 1, 1]] },
  { name: 'L', cells: [[0, 0, 1], [1, 1, 1]] }
];

export function rotate(p: Piece): Piece {
  const h = p.cells.length;
  const w = p.cells[0]!.length;
  const cells: Cell[][] = Array.from({ length: w }, (_, x) => Array.from({ length: h }, (_, y) => p.cells[h - 1 - y]![x]!));
  return { ...p, cells };
}
`;

export async function wait(ctx: Ctx, n: number) {
	await sleep(n);
	return !ctx.stopped;
}

/**
 * Bypass is on for the task's chat: the approval is granted without a card (like approval_mode "off"
 * on the agent). Shows a short done step so the user still sees what was allowed.
 */
function bypassed(uid: string, task: Owned<Task>, ctx: Ctx, what: string): boolean {
	if (!svc.missions.bypass(uid, task.thread_id)) return false;
	ctx.decision = 'approve';
	ctx.choice = 'once';
	emit(uid, 'step', { task_id: task.id, step_id: rid('byp'), title: `Allowed automatically: ${what}`, state: 'done', tool: 'approval', detail: 'Bypass is on for this chat', elapsed_ms: 0 }, task.thread_id);
	return true;
}

// Scripted approval runs (keywords in the prompt pick the scenario, so every card is demoable):
//   "privileged" / "install nginx"  -> a root-helper approval (once or deny only, exact command shown)
//   "allow always" / "choices"      -> an approval offering once, session, always and deny
//   "ask me" / "clarify"            -> the agent asks a question and waits for the reply
async function approvalFlow(uid: string, task: Owned<Task>, prompt: string, ctx: Ctx): Promise<boolean | null> {
	const kind = /privileged|install nginx|apt install/i.test(prompt)
		? 'privileged'
		: /allow always|choices/i.test(prompt)
			? 'choices'
			: /ask me|clarify/i.test(prompt)
				? 'clarify'
				: null;
	if (!kind) return null;
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const halt = () => {
		update({ status: 'stopped', finished_at: Date.now() });
		ctxs.delete(task.id);
		return false;
	};
	emit(uid, 'step', { task_id: task.id, step_id: 'a1', title: 'Looking at the server', state: 'running', tool: 'terminal', detail: '$ uname -a', elapsed_ms: 0 }, tid);
	if (!(await wait(ctx, 600))) return halt();
	task.steps_done += 1;
	emit(uid, 'step', { task_id: task.id, step_id: 'a1', title: 'Looking at the server', state: 'done', tool: 'terminal', detail: '$ uname -a', elapsed_ms: 600 }, tid);
	const id = rid(kind === 'clarify' ? 'clr' : 'apr');
	ctx.pendingId = id;
	ctx.privileged = kind === 'privileged';
	const auto = kind !== 'clarify' && bypassed(uid, task, ctx, kind === 'privileged' ? 'Install nginx on your server' : 'Restart the web service');
	if (auto) {
		ctx.pendingId = undefined;
	} else if (kind === 'clarify') {
		emit(uid, 'clarify_request', { task_id: task.id, clarify_id: id, question: 'Which domain should I point at this server?', choices: ['example.com', 'my-app.dev'] }, tid);
	} else if (kind === 'privileged') {
		emit(uid, 'approval_request', {
			task_id: task.id, approval_id: id, kind: 'privileged', summary: 'Install nginx on your server',
			command: 'apt-get install -y nginx', choices: ['once', 'session', 'always', 'deny'],
			privileged: { verb: 'apt install', args: ['nginx'], detail: 'Installs the nginx package system-wide (needs root).' }
		}, tid);
	} else {
		emit(uid, 'approval_request', {
			task_id: task.id, approval_id: id, summary: 'Restart the web service?',
			command: 'systemctl --user restart app.service', choices: ['once', 'session', 'always', 'deny']
		}, tid);
	}
	if (!auto) {
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return halt();
		update({ status: 'running' });
	}
	const reply =
		kind === 'clarify'
			? `Thanks. I will use ${ctx.answer}.`
			: ctx.decision === 'approve'
				? `Done. You approved this (${ctx.choice}).`
				: 'Okay, I did not change anything (denied).';
	const mid = rid('msg');
	const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
	emit(uid, 'delta', { task_id: task.id, message_id: mid, text: reply }, tid);
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	if (!(await answerInbox(uid, task, ctx))) return halt();
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
	return true;
}

// A scripted connector run: when the user mentions email and has Google connected, the agent
// searches Gmail, then asks before sending (gmail_send is a side-effect tool).
export async function connectorFlow(uid: string, task: Owned<Task>, prompt: string, ctx: Ctx): Promise<boolean | null> {
	if (!/e-?mail|gmail/i.test(prompt)) return null;
	if (!S.connectors.some((c) => c.user_id === uid && c.type === 'google' && c.status === 'connected')) return null;
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const step = async (id: string, title: string, tool: string, args: Record<string, unknown>, dur: number) => {
		const detail = JSON.stringify(args);
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'running', tool, detail, elapsed_ms: 0 }, tid);
		if (!(await wait(ctx, dur))) return false;
		task.steps_done += 1;
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'done', tool, detail, elapsed_ms: dur }, tid);
		emit(uid, 'task_update', strip(task), tid);
		return true;
	};
	const halt = () => {
		update({ status: 'stopped', finished_at: Date.now() });
		ctxs.delete(task.id);
		return false;
	};
	if (!(await step('g1', 'Searching Gmail', 'gmail_search', { query: 'from:me newer_than:7d' }, 700))) return halt();
	const args = { to: 'sam@example.com', subject: 'Weekly update', body: 'Hi Sam, here is the weekly update you asked for. Best, Synus' };
	if (!bypassed(uid, task, ctx, 'Send the weekly update to sam@example.com')) {
		emit(uid, 'approval_request', {
			task_id: task.id,
			approval_id: rid('apr'),
			summary: 'Send the weekly update to sam@example.com',
			tool: 'gmail_send',
			args
		}, tid);
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return halt();
		update({ status: 'running' });
	}
	const sent = ctx.decision === 'approve';
	if (sent && !(await step('g2', 'Sending an email', 'gmail_send', args, 600))) return halt();
	const reply = sent ? 'Done. I sent the weekly update to sam@example.com.' : 'Okay, I did not send anything. The draft is ready whenever you want it.';
	const mid = rid('msg');
	const msg: Owned<Message> = { id: mid, user_id: uid, thread_id: tid, role: 'assistant', content: reply, task_id: task.id, created_at: Date.now() };
	emit(uid, 'delta', { task_id: task.id, message_id: mid, text: reply }, tid);
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
	return true;
}

export async function runTask(uid: string, task: Owned<Task>, prompt: string) {
	const ctx: Ctx = { stopped: false, wake: null, decision: null };
	ctxs.set(task.id, ctx);
	const tid = task.thread_id;
	const update = (patch: Partial<Task>) => {
		Object.assign(task, patch);
		emit(uid, 'task_update', strip(task), tid);
	};
	const step = async (
		id: string,
		title: string,
		tool: string,
		detail: string,
		dur: number,
		result?: string
	): Promise<boolean> => {
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'running', tool, detail, elapsed_ms: 0 }, tid);
		if (!(await wait(ctx, dur))) return false;
		task.steps_done += 1;
		emit(uid, 'step', { task_id: task.id, step_id: id, title, state: 'done', tool, detail, elapsed_ms: dur, ...(result ? { result } : {}) }, tid);
		emit(uid, 'task_update', strip(task), tid);
		return true;
	};
	const stop = () => update({ status: 'stopped', finished_at: Date.now() });

	await sleep(500);
	update({ status: 'running' });
	if (/\bseo\b/i.test(prompt)) return void (await runAgentsDemo({ ...svc.agents, wait: (n) => wait(ctx, n), gate: ctx }, uid, task, tid).finally(() => ctxs.delete(task.id)));
	if ((await connectorFlow(uid, task, prompt, ctx)) !== null) return;
	if ((await approvalFlow(uid, task, prompt, ctx)) !== null) return;
	if (!(await wait(ctx, 1200))) return stop();

	if (!(await step('s1', 'Reading your request and planning the work', 'plan', `Goal: ${prompt.slice(0, 120)}`, 1400)))
		return stop();
	if (!(await step('s2', 'Creating the project folder', 'terminal', JSON.stringify({ command: 'mkdir -p ~/synus/projects/tetris-mobile && cd ~/synus/projects/tetris-mobile && npm create vite@latest . -- --template vanilla-ts' }), 1800, 'Scaffolding project in ~/synus/projects/tetris-mobile...\n\nDone. Now run:\n\n  npm install\n  npm run dev')))
		return stop();

	// What the live work view shows: tool steps with their arguments and results, files, a screenshot.
	// The files and the screenshot are made in richer modes, or when the prompt mentions live / watch / screenshot / file.
	const rich = task.mode !== 'fast' || /live|watch|screenshot|file/i.test(prompt);
	if (!(await step('r1', 'Reading the project setup', 'read_file', JSON.stringify({ path: 'package.json' }), 250, '{"name":"tetris-mobile","private":true,"version":"0.0.0","type":"module","scripts":{"dev":"vite","build":"tsc && vite build","test":"vitest run"}}'))) return stop();
	if (!(await step('r2', 'Looking up how pieces rotate', 'web_search', JSON.stringify({ query: 'tetris super rotation system wall kicks' }), 350, '5 results: tetris.wiki Super Rotation System, harddrop.com SRS, Wikipedia Tetris, ...'))) return stop();
	if (!(await step('r3', 'Reading the rotation rules', 'fetch_url', JSON.stringify({ url: 'https://tetris.wiki/Super_Rotation_System' }), 350, 'Super Rotation System: pieces rotate around a fixed centre; when blocked, up to four wall-kick offsets are tried.'))) return stop();
	if (!(await step('f1', 'Writing the pieces', 'write_file', JSON.stringify({ path: 'src/pieces.ts', content: PIECES_TS }), 300, `Wrote ${PIECES_TS.split('\n').length - 1} lines`))) return stop();
	if (rich) emitFile(uid, task, 'pieces.ts', 'text/plain', PIECES_TS);
	if (!(await step('f2', 'Fixing the rotation', 'patch', JSON.stringify({ path: 'src/pieces.ts', old_string: '  const cells: Cell[][] = Array.from({ length: w }, (_, x) => Array.from({ length: h }, (_, y) => p.cells[y]![x]!));', new_string: '  const cells: Cell[][] = Array.from({ length: w }, (_, x) => Array.from({ length: h }, (_, y) => p.cells[h - 1 - y]![x]!));' }), 250, 'Patched src/pieces.ts'))) return stop();
	if (!(await step('b1', 'Opening the game in the browser', 'browser_navigate', JSON.stringify({ url: 'http://localhost:5173' }), 300, 'Loaded "Tetris" (200)'))) return stop();
	if (!(await step('b2', 'Taking a screenshot', 'browser_vision', JSON.stringify({ question: 'Does the board render?' }), 350, 'The 10x20 board renders and the first piece is falling.'))) return stop();
	if (rich) emitFile(uid, task, 'screenshot.png', 'image/png', await mockPng());

	// Cross-server delegation: the agent hands a sub-task to another of the user's servers.
	if (/delegate/i.test(prompt)) {
		const online = S.nodes.filter((x) => x.user_id === uid && x.status === 'online');
		const target = online.find((x) => x.id !== task.node_id) ?? online[0];
		if (target) {
			const child: Owned<Task> = {
				id: rid('tsk'), user_id: uid, thread_id: tid, node_id: target.id, parent_task_id: task.id,
				title: 'Check the staging environment', status: 'running', mode: 'fast', model: task.model,
				started_at: Date.now(), finished_at: null, steps_done: 0
			};
			S.tasks.push(child);
			emit(uid, 'task_update', strip(child), tid);
			emit(uid, 'step', { task_id: child.id, step_id: 'c1', title: 'Checking disk and memory on this server', state: 'running', tool: 'terminal', detail: '$ df -h && free -m', elapsed_ms: 0 }, tid);
			if (!(await wait(ctx, 1000))) return stop();
			emit(uid, 'step', { task_id: child.id, step_id: 'c1', title: 'Checking disk and memory on this server', state: 'done', tool: 'terminal', detail: '$ df -h && free -m', elapsed_ms: 1000 }, tid);
			child.steps_done = 1;
			child.status = 'done';
			child.finished_at = Date.now();
			emit(uid, 'task_update', strip(child), tid);
		}
	}

	// two-subagent demo: old saved "team" tasks, or any game-building prompt
	if (task.mode === 'team' || /\bgame\b/i.test(prompt)) {
		const subs = [
			{ id: 'a1', goal: 'Game engine: tetromino movement, rotation, line clears', lines: ['Defining the 7 tetrominoes and rotation tables. ', 'Implementing collision checks against the board. ', 'Line clear and scoring: 100 / 300 / 500 / 800. '] },
			{ id: 'a2', goal: 'Mobile UI: swipe and tap controls, responsive canvas', lines: ['Setting up a 10x20 canvas that scales to the screen. ', 'Swipe left/right to move, tap to rotate, swipe down to drop. ', 'Adding haptic feedback and a pause button. '] }
		];
		if (!(await step('d1', 'Splitting the work between two helpers', 'delegate_task', JSON.stringify({ tasks: subs.map((x) => ({ goal: x.goal })) }), 250))) return stop();
		for (const s of subs) emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'running' }, tid);
		for (let i = 0; i < 3; i++) {
			for (const s of subs) {
				if (!(await wait(ctx, 700))) return stop();
				emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'running', text: s.lines[i] }, tid);
			}
		}
		for (const s of subs) emit(uid, 'subagent_delta', { task_id: task.id, subagent_id: s.id, goal: s.goal, state: 'done' }, tid);
	} else if (task.mode === 'deep') {
		if (!(await step('s3', 'Implementing the game loop and pieces', 'editor', 'Wrote src/game.ts (212 lines), src/pieces.ts (64 lines)', 2200))) return stop();
	}

	if (!(await step('s4', 'Installing dependencies and running the tests', 'terminal', JSON.stringify({ command: 'npm install && npm test' }), 2000, 'added 41 packages in 6s\n\n> tetris-mobile@0.1.0 test\n> vitest run\n\n ✓ src/pieces.test.ts (8)\n ✓ src/board.test.ts (4)\n\n Test Files  2 passed (2)\n      Tests  12 passed (12)')))
		return stop();

	if (task.mode !== 'fast' && bypassed(uid, task, ctx, 'Publish the game with nginx')) {
		if (!(await step('s5', 'Publishing with nginx', 'terminal', '$ sudo cp -r dist/* /var/www/tetris\n$ sudo nginx -s reload', 1600)))
			return stop();
	} else if (task.mode !== 'fast') {
		const approvalId = rid('apr');
		emit(uid, 'approval_request', {
			task_id: task.id,
			approval_id: approvalId,
			summary: 'Publish the game on your server with nginx so you can open it on your phone?',
			command: 'sudo cp -r dist/* /var/www/tetris && sudo nginx -s reload'
		}, tid);
		update({ status: 'waiting' });
		await new Promise<void>((r) => (ctx.wake = r));
		if (ctx.stopped) return stop();
		update({ status: 'running' });
		if (ctx.decision === 'approve') {
			if (!(await step('s5', 'Publishing with nginx', 'terminal', '$ sudo cp -r dist/* /var/www/tetris\n$ sudo nginx -s reload', 1600)))
				return stop();
		}
	}

	const deployed = task.mode !== 'fast' && ctx.decision === 'approve';
	const reply =
		`Done. I built a mobile-friendly Tetris-style game in \`~/synus/projects/tetris-mobile\`.\n\n` +
		`**What's in it**\n- Seven pieces with rotation, ghost piece and line-clear scoring\n- Swipe and tap controls sized for thumbs\n- A pause button and a saved high score\n\n` +
		(deployed
			? `It's live on your server. Open it from your phone on the same network.\n\n`
			: `I left it unpublished${task.mode === 'fast' ? '' : ' as you asked'}. To try it locally:\n\n`) +
		'```bash\ncd ~/synus/projects/tetris-mobile\nnpm run dev -- --host\n```\n\n' +
		`Want me to add sound effects, or package it as an installable PWA next?`;

	const mid = rid('msg');
	const chunks = reply.match(/\S+\s*/g) ?? [reply];
	for (let i = 0; i < chunks.length; i += 2) {
		if (!(await wait(ctx, 45))) return stop();
		emit(uid, 'delta', { task_id: task.id, message_id: mid, text: chunks.slice(i, i + 2).join('') }, tid);
	}
	const msg: Owned<Message> = {
		id: mid,
		user_id: uid,
		thread_id: tid,
		role: 'assistant',
		content: reply,
		task_id: task.id,
		created_at: Date.now()
	};
	S.messages.push(msg);
	emit(uid, 'message', strip(msg), tid);
	if (!(await answerInbox(uid, task, ctx))) return stop();
	update({ status: 'done', finished_at: Date.now() });
	ctxs.delete(task.id);
}
