// ChoiceCard (design system v2): letter keys, collapse after pick, free text, pending/error, undo.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import ChoiceCard from './ChoiceCard.svelte';
import type { ChoiceOption } from '$lib/bots/types';

const options: ChoiceOption[] = [
	{ value: 'send', label: 'Send reply' },
	{ value: 'hold', label: 'Hold off' },
	{ value: 'dm', label: 'Also DM the seller', hint: 'Opens a new chat' }
];

afterEach(() => {
	cleanup();
	vi.useRealTimers();
});

const card = () => screen.getByTestId('choice-card');

describe('ChoiceCard', () => {
	it('renders lettered rows', () => {
		render(ChoiceCard, { title: 'Want me to send that to Lilet?', options, onpick: () => {} });
		const rows = screen.getAllByTestId('choice-option');
		expect(rows).toHaveLength(3);
		expect(rows[0].textContent).toContain('A');
		expect(rows[2].getAttribute('aria-keyshortcuts')).toBe('C');
		expect(card().dataset.state).toBe('open');
	});

	it('a letter key picks while the card has focus, then collapses', async () => {
		const onpick = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick });
		card().focus();
		await fireEvent.keyDown(card(), { key: 'b' });
		await tick();
		expect(onpick).toHaveBeenCalledWith('hold', undefined);
		expect(card().dataset.state).toBe('done');
		expect(screen.queryAllByTestId('choice-option')).toHaveLength(0);
		const row = screen.getByTestId('choice-picked');
		expect(row.textContent).toContain('B');
		expect(row.textContent).toContain('Hold off');
		expect(screen.getByTestId('choice-live').textContent).toContain('Chose B: Hold off');
	});

	it('ignores letters beyond the options and keys with modifiers', async () => {
		const onpick = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick });
		await fireEvent.keyDown(card(), { key: 'z' });
		await fireEvent.keyDown(card(), { key: 'a', ctrlKey: true });
		expect(onpick).not.toHaveBeenCalled();
	});

	it('clicking a row picks it', async () => {
		const onpick = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick });
		await fireEvent.click(screen.getAllByTestId('choice-option')[0]);
		expect(onpick).toHaveBeenCalledWith('send', undefined);
		expect(card().dataset.state).toBe('done');
	});

	it('free text sends the typed answer and letter keys do not fire inside the input', async () => {
		const onpick = vi.fn();
		render(ChoiceCard, { title: 'Which repo?', options, onpick, allowText: true });
		const input = screen.getByTestId('choice-text') as HTMLInputElement;
		await fireEvent.keyDown(input, { key: 'a' });
		expect(onpick).not.toHaveBeenCalled();
		await fireEvent.input(input, { target: { value: 'the docs one' } });
		await fireEvent.submit(screen.getByTestId('choice-text-form'));
		await tick();
		expect(onpick).toHaveBeenCalledWith('text', 'the docs one');
		expect(card().dataset.state).toBe('done');
		expect(screen.getByTestId('choice-picked').textContent).toContain('the docs one');
	});

	it('shows a spinner while the pick is pending, then done', async () => {
		let resolve!: () => void;
		const onpick = vi.fn(() => new Promise<void>((r) => (resolve = r)));
		render(ChoiceCard, { title: 'Approve?', options, onpick });
		await fireEvent.click(screen.getAllByTestId('choice-option')[1]);
		expect(card().dataset.state).toBe('pending');
		expect(screen.getAllByTestId('choice-option')[1].getAttribute('aria-busy')).toBe('true');
		resolve();
		await new Promise((r) => setTimeout(r, 0));
		await tick();
		expect(card().dataset.state).toBe('done');
	});

	it('a failed pick shows the error and retry calls onpick again', async () => {
		const onpick = vi.fn().mockRejectedValueOnce(new Error('Hub is offline')).mockResolvedValueOnce(undefined);
		render(ChoiceCard, { title: 'Approve?', options, onpick });
		await fireEvent.click(screen.getAllByTestId('choice-option')[0]);
		await new Promise((r) => setTimeout(r, 0));
		await tick();
		expect(card().dataset.state).toBe('error');
		expect(screen.getByTestId('choice-error').textContent).toContain('Hub is offline');
		await fireEvent.click(screen.getByTestId('choice-retry'));
		await new Promise((r) => setTimeout(r, 0));
		await tick();
		expect(onpick).toHaveBeenCalledTimes(2);
		expect(card().dataset.state).toBe('done');
	});

	it('undo reopens the card within the window', async () => {
		const onundo = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick: () => {}, undoable: 3, onundo });
		await fireEvent.keyDown(card(), { key: 'a' });
		await tick();
		await fireEvent.click(screen.getByTestId('choice-undo'));
		expect(onundo).toHaveBeenCalled();
		expect(card().dataset.state).toBe('open');
		expect(screen.getAllByTestId('choice-option')).toHaveLength(3);
	});

	it('expired cards do not pick and say so', async () => {
		const onpick = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick, state: 'expired' });
		await fireEvent.keyDown(card(), { key: 'a' });
		expect(onpick).not.toHaveBeenCalled();
		expect(card().textContent).toContain('No longer needed');
	});

	it('dismiss button and Escape call ondismiss', async () => {
		const ondismiss = vi.fn();
		render(ChoiceCard, { title: 'Send it?', options, onpick: () => {}, dismissible: true, ondismiss });
		await fireEvent.click(screen.getByTestId('choice-dismiss'));
		await fireEvent.keyDown(card(), { key: 'Escape' });
		expect(ondismiss).toHaveBeenCalledTimes(2);
	});

	it('is a quiet bubble with the check at the right once picked', async () => {
		render(ChoiceCard, { title: 'Send it?', options, onpick: () => {} });
		expect(card().className).toContain('bg-bubble-bot');
		expect(card().className).not.toMatch(/border/);
		await fireEvent.click(screen.getAllByTestId('choice-option')[0]);
		await tick();
		const row = screen.getByTestId('choice-picked');
		expect(row.lastElementChild?.tagName.toLowerCase() === 'svg').toBeTruthy();
	});
});
