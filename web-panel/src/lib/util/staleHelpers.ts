import { ms } from './time';

/** failed helpers older than this drop out of the sidebar tree */
export const STALE_FAILED_MS = 12 * 60 * 60 * 1000;

/**
 * Whether a helper still belongs in the sidebar tree. Only failed helpers can go stale: one whose end
 * time (unix ms or seconds, number or date string) is more than 12 hours old is hidden. A failed helper
 * with no end time stays only while its task is still running. Every other status is always kept.
 */
export function isHelperVisible(
	a: { status: string; ended_at?: number | string | null },
	taskRunning: boolean,
	now = Date.now()
): boolean {
	if (a.status !== 'failed') return true;
	const end = ms(a.ended_at);
	if (!end) return taskRunning;
	return now - end <= STALE_FAILED_MS;
}
