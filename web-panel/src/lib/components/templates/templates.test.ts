import { describe, expect, it } from 'vitest';
import { filterTemplates, shareSummary, splitConnectors } from './templates';
import type { BotTemplate } from '$lib/bots/types';

const t = (id: string, category: string, extra: Partial<BotTemplate> = {}): BotTemplate => ({
	id,
	name: id,
	description: `about ${id}`,
	look: { shape: 'orb', color: 1 },
	category,
	...extra
});
const list = [t('Inbox Triage', 'General', { connectors: ['Gmail'] }), t('Lead Finder', 'Sales'), t('Bug Repro', 'Engineering')];

describe('filterTemplates', () => {
	it('All and empty category keep everything', () => {
		expect(filterTemplates(list, '', 'All')).toHaveLength(3);
		expect(filterTemplates(list, '', '')).toHaveLength(3);
	});
	it('filters by category, case-insensitive', () => {
		expect(filterTemplates(list, '', 'sales').map((x) => x.id)).toEqual(['Lead Finder']);
	});
	it('searches name, description and connectors', () => {
		expect(filterTemplates(list, 'gmail', 'All').map((x) => x.id)).toEqual(['Inbox Triage']);
		expect(filterTemplates(list, '  BUG ', 'All').map((x) => x.id)).toEqual(['Bug Repro']);
		expect(filterTemplates(list, 'bug', 'Sales')).toEqual([]);
	});
});

describe('splitConnectors', () => {
	it('caps at 3 and counts the rest', () => {
		expect(splitConnectors(['a', 'b', 'c', 'd', 'e'])).toEqual({ shown: ['a', 'b', 'c'], more: 2 });
		expect(splitConnectors(undefined)).toEqual({ shown: [], more: 0 });
	});
});

describe('shareSummary', () => {
	it('names what is kept and left out', () => {
		expect(shareSummary(2, 2)).toBe(
			'Keeping 2 memories and 2 connectors; leaving out personal memories, secrets and chat history.'
		);
		expect(shareSummary(1, 0)).toBe('Keeping 1 memory; leaving out personal memories, secrets and chat history.');
		expect(shareSummary(0, 0)).toMatch(/^Keeping only the instructions;/);
	});
});
