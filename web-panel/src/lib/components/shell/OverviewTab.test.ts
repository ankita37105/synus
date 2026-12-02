// OverviewTab: sections render and "See all" / rows drill into the full tabs.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';

vi.mock('$lib/api', () => ({
	api: {
		routines: vi.fn(async () => [
			{ id: 'r1', botId: 'b1', name: 'Morning brief', instruction: '', schedules: [{ cron: '0 9 * * *', tz: 'UTC' }], enabled: true, createdBy: 'user' }
		])
	}
}));
import OverviewTab from './OverviewTab.svelte';

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});
const bot = { id: 'b1', name: 'Alfred', label: 'Chief of staff', avatar: { shape: 'orb', color: 1 } } as any;
const q = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);

describe('OverviewTab', () => {
	it('shows identity and drills into tabs', async () => {
		const ondrill = vi.fn();
		comps.push(mount(OverviewTab, { target: document.body, props: { bot, runsOn: 'Synus cloud', fileCount: 2, files: [{ id: 'f', name: 'a.txt' }] as any, ondrill } }));
		flushSync();
		await new Promise((r) => setTimeout(r, 0));
		flushSync();
		expect(q('overview-identity')?.textContent).toContain('Alfred');
		expect(q('overview-runs-on')?.textContent).toContain('Synus cloud');
		q('overview-routine')!.click();
		expect(ondrill).toHaveBeenCalledWith('routines', 'r1');
		q('panel-section-add')!.click();
		expect(ondrill).toHaveBeenCalledWith('routines', 'new');
		q('overview-see-files')!.click();
		expect(ondrill).toHaveBeenCalledWith('files');
		q('overview-board')!.click();
		expect(ondrill).toHaveBeenCalledWith('board');
	});
});
