// PlanCard: numbered steps with connector, per-step state, priority word, collapsible.
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import PlanCard, { planSummary, type PlanStep } from './PlanCard.svelte';

afterEach(cleanup);

const steps: PlanStep[] = [
	{ id: 'a', title: 'Ship redirects', why: 'Highest return', state: 'done', priority: 'critical' },
	{ id: 'b', title: 'Compress heroes', state: 'running' },
	{ id: 'c', title: 'Connect Search Console', state: 'blocked', priority: 'enabler' },
	{ id: 'd', title: 'Write FAQ', state: 'pending' }
];

describe('PlanCard', () => {
	it('renders nothing without steps', () => {
		render(PlanCard, { steps: [] });
		expect(screen.queryByTestId('plan-card')).toBeNull();
	});

	it('renders steps with state, number, priority and connectors between them', () => {
		render(PlanCard, { title: 'Optimization plan', steps });
		const rows = screen.getAllByTestId('plan-step');
		expect(rows.map((r) => r.dataset.state)).toEqual(['done', 'running', 'blocked', 'pending']);
		expect(screen.getByText('Optimization plan')).toBeTruthy();
		expect(screen.getAllByTestId('plan-priority').map((e) => e.textContent)).toEqual(['critical', 'enabler']);
		expect(screen.getAllByTestId('plan-connector')).toHaveLength(3);
		expect(rows[3].textContent).toContain('4'); // pending shows its number
		expect(rows[1].querySelector('[role="status"]')).toBeTruthy(); // spinner
		expect(screen.getByText('Highest return')).toBeTruthy();
	});

	it('summarises progress', () => {
		expect(planSummary(steps)).toBe('1 of 4 done, 1 needs you');
		expect(planSummary([{ state: 'done' }])).toBe('1 of 1 done');
	});

	it('collapses and expands', async () => {
		render(PlanCard, { steps });
		const t = screen.getByTestId('plan-toggle');
		expect(t.getAttribute('aria-expanded')).toBe('true');
		await fireEvent.click(t);
		expect(t.getAttribute('aria-expanded')).toBe('false');
		expect(screen.queryByTestId('plan-steps')).toBeNull();
		expect(screen.getByTestId('plan-summary').textContent).toContain('1 of 4');
		await fireEvent.click(t);
		expect(screen.getAllByTestId('plan-step')).toHaveLength(4);
	});

	it('starts folded when asked', () => {
		render(PlanCard, { steps, collapsed: true });
		expect(screen.queryByTestId('plan-steps')).toBeNull();
	});
});
