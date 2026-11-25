import { describe, expect, it } from 'vitest';
import { filterPacks, packReviewNotes, packToCard, parseTemplateOrPackFile } from './templates';
import type { Manifest, Pack, PackReview } from '$lib/api/templates';

const bot = (name: string, routines = 1): Manifest => ({
	format: 'synus.bot/v1',
	name,
	look: { shape: 'orb', color: 2 },
	instructions: 'Do the job.',
	routines: Array.from({ length: routines }, (_, i) => ({ name: `R${i}`, prompt: 'p', cron: '0 9 * * *', when: 'Daily', quiet: true }))
});
const pack: Pack = {
	format: 'synus.pack/v1',
	slug: 'founder-ops',
	name: 'Founder ops',
	description: 'A small team.',
	author: 'Synus',
	folders: [{ name: 'Desk' }, { name: 'Shipping' }],
	bots: [
		{ folder: 'Desk', template: 'daily-brief', bot: bot('Daily Brief', 2) },
		{ folder: 'Shipping', template: 'release-watcher', bot: bot('Release Watcher', 1) }
	]
};

describe('packToCard', () => {
	it('lists the folders, the bots and the routine count', () => {
		const c = packToCard(pack);
		expect(c.id).toBe('founder-ops');
		expect(c.folders).toEqual(['Desk', 'Shipping']);
		expect(c.bots.map((b) => b.name)).toEqual(['Daily Brief', 'Release Watcher']);
		expect(c.routines).toBe(3);
		expect(c.author).toBe('Synus');
	});
	it('falls back to a slug from the name and skips bots that are not resolved', () => {
		const c = packToCard({ ...pack, slug: undefined, bots: [{ template: 'x' }] });
		expect(c.id).toBe('founder-ops');
		expect(c.bots).toEqual([]);
	});
});

describe('filterPacks', () => {
	const cards = [packToCard(pack), packToCard({ ...pack, slug: 'ops', name: 'Ops bot', description: 'Servers', folders: [{ name: 'Ops' }] })];
	it('keeps all for an empty query', () => expect(filterPacks(cards, '  ')).toHaveLength(2));
	it('matches name, description, folder and bot names', () => {
		expect(filterPacks(cards, 'servers').map((c) => c.id)).toEqual(['ops']);
		expect(filterPacks(cards, 'shipping').map((c) => c.id)).toEqual(['founder-ops']);
		expect(filterPacks(cards, 'release watcher')).toHaveLength(2);
		expect(filterPacks(cards, 'zzz')).toEqual([]);
	});
});

describe('parseTemplateOrPackFile', () => {
	it('recognises a pack, a bare or wrapped one', () => {
		const a = parseTemplateOrPackFile(JSON.stringify(pack));
		expect('kind' in a && a.kind).toBe('pack');
		const b = parseTemplateOrPackFile(JSON.stringify({ pack }));
		expect('kind' in b && b.kind).toBe('pack');
	});
	it('still reads a single bot template', () => {
		const r = parseTemplateOrPackFile(JSON.stringify(bot('Solo')));
		expect('kind' in r && r.kind).toBe('bot');
	});
	it('refuses bad files with a plain message', () => {
		expect(parseTemplateOrPackFile('nope')).toEqual({ error: 'That file is not valid JSON.' });
		expect(parseTemplateOrPackFile(JSON.stringify({ ...pack, bots: [] }))).toEqual({ error: 'This pack has no bots in it.' });
		const other = parseTemplateOrPackFile(JSON.stringify({ format: 'something/else' }));
		expect('error' in other && other.error).toMatch(/synus\.pack\/v1/);
		expect('error' in parseTemplateOrPackFile('x'.repeat(1024 * 1024 + 1))).toBe(true);
	});
});

describe('packReviewNotes', () => {
	it('lists what was removed, unknown connectors and skills, then the hub warnings', () => {
		const review = {
			pack,
			source: 'file',
			folders: [],
			bots: [{ unknown_skills: ['unknown-skill'] }, { unknown_skills: ['unknown-skill'] }],
			connectors: [{ id: 'weird', name: 'weird', connected: false, known: false }],
			routines: 0,
			stripped: [{ field: 'instructions', reason: 'API key' }],
			warnings: ['Routines are added switched off.']
		} as unknown as PackReview;
		expect(packReviewNotes(review)).toEqual([
			'Removed instructions: API key',
			'Connectors this Synus does not know: weird.',
			'Skills not installed here: unknown-skill. The bots work without them.',
			'Routines are added switched off.'
		]);
	});
});
