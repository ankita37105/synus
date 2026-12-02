// NewBotDialog flow: Next drafts via the injected model call; success fills the review step with the
// model's draft, any failure silently falls back to the keyword draft; Cancel while drafting stays on
// the question; "Set it up myself" skips to an empty form.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import NewBotDialog, { type ModelDraft } from './NewBotDialog.svelte';
import { draftFromAnswer } from './newBotDraft';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

// jsdom has no Web Animations; svelte transitions call element.animate
beforeEach(() => {
	if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = function () {};
	if (!Element.prototype.animate)
		Element.prototype.animate = function () {
			const a = { cancel() {}, finish() {}, onfinish: null as null | (() => void), play() {}, pause() {}, currentTime: 0 };
			setTimeout(() => a.onfinish?.(), 0);
			return a as unknown as Animation;
		};
});

afterEach(() => {
	cleanup();
});

const good: ModelDraft = { name: 'Juniper', label: 'Inbox', instructions: 'Triage the mail every morning.', shape: 'hex', color: 5 };

function open(draft: (g: string, s: AbortSignal) => Promise<ModelDraft>, extra: Record<string, unknown> = {}) {
	const onclose = vi.fn();
	render(NewBotDialog, { open: true, draft, onclose, ...extra } as any);
	return { onclose };
}
const step = () => screen.getByTestId('new-bot-dialog').dataset.step;
const goal = () => screen.getByRole('textbox') as HTMLTextAreaElement;
const nextBtn = () => screen.getByRole('button', { name: 'Next' });
async function type(text: string) {
	await fireEvent.input(goal(), { target: { value: text } });
}

describe('NewBotDialog drafting flow', () => {
	it('starts at the question with Next disabled until something is typed', async () => {
		open(vi.fn());
		expect(step()).toBe('ask');
		expect((nextBtn() as HTMLButtonElement).disabled).toBe(true);
		await type('Triage my inbox');
		expect((nextBtn() as HTMLButtonElement).disabled).toBe(false);
	});

	it('example chips fill the answer', async () => {
		open(vi.fn());
		const chip = screen.getByTestId('new-bot-examples').querySelector('button')!;
		await fireEvent.click(chip);
		expect(goal().value).toBe(chip.textContent);
	});

	it('Next: a good model draft fills the review step', async () => {
		const draft = vi.fn(async () => good);
		open(draft);
		await type('Triage my inbox');
		await fireEvent.click(nextBtn());
		await waitFor(() => expect(step()).toBe('review'));
		expect(draft).toHaveBeenCalledWith('Triage my inbox', expect.any(AbortSignal));
		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('Juniper');
		expect((screen.getByLabelText('Label') as HTMLInputElement).value).toBe('Inbox');
		expect(screen.getByTestId('new-bot-label-chip').textContent).toBe('Inbox');
		expect(screen.getByTestId('new-bot-instructions-preview').textContent).toContain('Triage the mail');
		expect(screen.queryByTestId('new-bot-error')).toBeNull();
	});

	it('shows a Drafting status while the model call is pending', async () => {
		let release!: (d: ModelDraft) => void;
		open(() => new Promise<ModelDraft>((r) => (release = r)));
		await type('Triage my inbox');
		await fireEvent.click(nextBtn());
		await waitFor(() => expect(screen.getByTestId('new-bot-drafting').textContent).toContain('Drafting'));
		expect(screen.getByTestId('new-bot-drafting').getAttribute('role')).toBe('status');
		expect(step()).toBe('ask');
		release(good);
		await waitFor(() => expect(step()).toBe('review'));
		expect(screen.queryByTestId('new-bot-drafting')?.textContent?.trim() ?? '').toBe('');
	});

	it('Next: a failing model call falls back to the keyword draft with no error shown', async () => {
		const answer = 'Triage my inbox and draft replies';
		open(vi.fn(async () => {
			throw new Error('429 quota');
		}));
		await type(answer);
		await fireEvent.click(nextBtn());
		await waitFor(() => expect(step()).toBe('review'));
		const kw = draftFromAnswer(answer);
		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe(kw.name);
		expect(screen.queryByTestId('new-bot-error')).toBeNull();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('an unusable model draft (bad shape) also falls back to the keyword draft', async () => {
		const answer = 'Review pull requests';
		open(vi.fn(async () => ({ ...good, shape: 'blob-of-doom' })));
		await type(answer);
		await fireEvent.click(nextBtn());
		await waitFor(() => expect(step()).toBe('review'));
		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe(draftFromAnswer(answer).name);
	});

	it('Cancel while drafting aborts the call and stays on the question with the answer kept', async () => {
		let signal!: AbortSignal;
		let release!: (d: ModelDraft) => void;
		open((_g, s) => {
			signal = s;
			return new Promise<ModelDraft>((r) => (release = r));
		});
		await type('Triage my inbox');
		await fireEvent.click(nextBtn());
		const cancel = await screen.findByTestId('new-bot-draft-cancel');
		await fireEvent.click(cancel);
		expect(signal.aborted).toBe(true);
		expect(screen.queryByTestId('new-bot-drafting')?.textContent?.trim() ?? '').toBe('');
		// a late answer from the cancelled call must not move the dialog on
		release(good);
		await new Promise((r) => setTimeout(r, 20));
		expect(step()).toBe('ask');
		expect(goal().value).toBe('Triage my inbox');
	});

	it('"Set it up myself" opens an empty review form with instructions editable', async () => {
		const draft = vi.fn();
		open(draft);
		await fireEvent.click(screen.getByTestId('new-bot-manual'));
		expect(step()).toBe('review');
		expect(draft).not.toHaveBeenCalled();
		expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('');
		expect(screen.getByLabelText('Instructions')).toBeTruthy();
	});

	it('Create bot with no name shows the name error and does not leave the dialog', async () => {
		const { onclose } = open(vi.fn());
		await fireEvent.click(screen.getByTestId('new-bot-manual'));
		await fireEvent.click(screen.getByRole('button', { name: 'Create bot' }));
		await waitFor(() => expect(screen.getByTestId('new-bot-error').textContent).toMatch(/name/i));
		expect(onclose).not.toHaveBeenCalled();
		expect(step()).toBe('review');
	});

	it('Back from review returns to the question; the footer Cancel closes', async () => {
		const { onclose } = open(vi.fn());
		await fireEvent.click(screen.getByTestId('new-bot-manual'));
		await fireEvent.click(screen.getByRole('button', { name: 'Back' }));
		expect(step()).toBe('ask');
		await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(onclose).toHaveBeenCalledOnce();
	});
});
