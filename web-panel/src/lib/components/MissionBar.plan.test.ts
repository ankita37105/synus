// MissionBar: the mission plan is a PlanCard, folded by default, opened by its toggle.
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/svelte';
import MissionBar from './MissionBar.svelte';
import { missions, normMission, normPlan } from '$lib/state/missions.svelte';

afterEach(() => {
	cleanup();
	missions.byThread = {};
});

const base = { thread_id: 't1', goal: 'Ship it', state: 'active', cycle: 2, daily_cap: 200, updated_at: 1 };

describe('mission plan', () => {
	it('normPlan keeps good steps, fixes unknown states and caps at 12', () => {
		const raw = [{ title: ' A ', state: 'done', note: ' n ' }, { title: '', state: 'done' }, { title: 'B', state: 'odd' }, 'x'];
		for (let i = 0; i < 20; i++) raw.push({ title: `s${i}`, state: 'pending' });
		const out = normPlan(raw);
		expect(out).toHaveLength(12);
		expect(out[0]).toEqual({ title: 'A', state: 'done', note: 'n' });
		expect(out[1]).toEqual({ title: 'B', state: 'pending' });
		expect(normPlan(undefined)).toEqual([]);
		expect(normMission({ ...base }, 't1')?.plan).toEqual([]);
	});

	it('shows no plan card without a plan', () => {
		missions.byThread = { t1: normMission(base, 't1') };
		render(MissionBar, { threadId: 't1' });
		expect(screen.queryByTestId('mission-plan')).toBeNull();
	});

	it('shows the plan as a chip, then its steps', async () => {
		missions.byThread = {
			t1: normMission({ ...base, plan: [{ title: 'Scaffold', state: 'done' }, { title: 'Tests', state: 'running', note: 'half way' }] }, 't1')
		};
		render(MissionBar, { threadId: 't1' });
		expect(screen.getByTestId('mission-plan-chip').textContent).toContain('1 of 2 done');
		expect(screen.queryByTestId('mission-plan')).toBeNull();
		await fireEvent.click(screen.getByTestId('mission-plan-chip'));
		expect(screen.getAllByTestId('plan-step')).toHaveLength(2);
		expect(screen.getByText('half way')).toBeTruthy();
	});
});
