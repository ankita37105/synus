import { describe, expect, it } from 'vitest';
import { manifestToTemplate, parseLinkInput, parseTemplateFile, prettyConnector, reviewNotes, reviewToDetail, slugify } from './templates';
import type { Manifest, Review } from '$lib/api/templates';

const manifest: Manifest = {
	format: 'synus.bot/v1',
	slug: 'daily-brief',
	name: 'Daily Brief',
	description: 'One short morning note.',
	category: 'Personal',
	author: 'Synus',
	look: { shape: 'spark', color: 3 },
	instructions: 'You write one morning brief a day.',
	memories: [{ kind: 'preference', text: 'Under 200 words.' }],
	connectors: ['google-calendar-mcp', 'slack'],
	routines: [{ name: 'Morning brief', prompt: 'Write it.', cron: '0 8 * * 1-5', when: 'Weekdays at 8:00', quiet: false }]
};

describe('manifestToTemplate', () => {
	it('maps the manifest to a card, naming connectors from the catalog or prettifying the id', () => {
		expect(manifestToTemplate(manifest, { slack: 'Slack' })).toEqual({
			id: 'daily-brief',
			name: 'Daily Brief',
			description: 'One short morning note.',
			look: { shape: 'spark', color: 3 },
			category: 'Personal',
			author: 'Synus',
			connectors: ['Google Calendar', 'Slack'],
			routines: 1
		});
	});
	it('falls back to a slug of the name and tolerates missing fields', () => {
		const t = manifestToTemplate({ format: 'synus.bot/v1', name: 'My Bot!', look: { shape: 'orb', color: 1 }, instructions: 'x' });
		expect(t.id).toBe('my-bot');
		expect(t.description).toBe('');
		expect(t.routines).toBe(0);
		expect(t).not.toHaveProperty('category');
	});
});

describe('reviewToDetail', () => {
	const review: Review = {
		manifest,
		source: 'gallery',
		connectors: [
			{ id: 'google-calendar-mcp', name: 'Google Calendar', connected: true, known: true },
			{ id: 'slack', name: 'Slack', connected: false, known: true }
		],
		unknown_skills: [],
		stripped: [],
		warnings: []
	};
	it('maps routines to {name, schedule: when} and connectors from the review', () => {
		const d = reviewToDetail(review, '2026-11-20T00:00:00Z');
		expect(d.routineList).toEqual([{ name: 'Morning brief', schedule: 'Weekdays at 8:00' }]);
		expect(d.routines).toBe(1);
		expect(d.connections).toEqual([
			{ name: 'Google Calendar', connected: true },
			{ name: 'Slack', connected: false }
		]);
		expect(d.memories).toEqual(['Under 200 words.']);
		expect(d.instructions).toBe('You write one morning brief a day.');
		expect(d.updatedAt).toBe('2026-11-20T00:00:00Z');
	});
});

describe('parseLinkInput', () => {
	it('takes a full url, a path or a bare id', () => {
		expect(parseLinkInput('https://synus.example/t/abc123XYZ?x=1')).toBe('abc123XYZ');
		expect(parseLinkInput('/t/abc123')).toBe('abc123');
		expect(parseLinkInput('  abc123xyz  ')).toBe('abc123xyz');
	});
	it('rejects junk', () => {
		expect(parseLinkInput('')).toBeNull();
		expect(parseLinkInput('hi')).toBeNull();
		expect(parseLinkInput('two words here')).toBeNull();
	});
});

describe('parseTemplateFile', () => {
	it('accepts a manifest, also wrapped as {template}', () => {
		expect('manifest' in parseTemplateFile(JSON.stringify(manifest))).toBe(true);
		expect('manifest' in parseTemplateFile(JSON.stringify({ template: { manifest } }))).toBe(true);
		expect('manifest' in parseTemplateFile(JSON.stringify({ manifest }))).toBe(true);
	});
	it('explains bad files', () => {
		expect(parseTemplateFile('nope')).toEqual({ error: 'That file is not valid JSON.' });
		expect(parseTemplateFile('{"format":"other"}')).toMatchObject({ error: expect.stringContaining('synus.bot/v1') });
		expect(parseTemplateFile('x'.repeat(300 * 1024))).toMatchObject({ error: expect.stringContaining('256 KB') });
	});
});

describe('prettyConnector / slugify', () => {
	it('prettifies ids', () => {
		expect(prettyConnector('google-calendar-mcp')).toBe('Google Calendar');
		expect(prettyConnector('slack')).toBe('Slack');
	});
	it('slugifies names', () => {
		expect(slugify('Inbox  Triage!')).toBe('inbox-triage');
		expect(slugify('???')).toBe('bot');
	});
});

describe('reviewNotes', () => {
	it('lists removed text, unknown skills and unknown connectors', () => {
		const notes = reviewNotes({
			manifest,
			source: 'file',
			connectors: [{ id: 'nope', name: 'nope', connected: false, known: false }],
			unknown_skills: ['unknown-skill'],
			stripped: [{ field: 'memories[1]', reason: 'contains an email address; removed' }],
			warnings: ['careful']
		});
		expect(notes).toEqual([
			'Removed memories[1]: contains an email address; removed',
			'Skills not installed here: unknown-skill. The bot works without them.',
			'Connectors this Synus does not know: nope.',
			'careful'
		]);
	});
});
