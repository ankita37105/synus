import { describe, expect, it } from 'vitest';
import { EXAMPLE_CHIPS, draftFromAnswer, suggestLabel, suggestName, previewText } from './newBotDraft';

describe('newBotDraft', () => {
	it('gives the same name for the same answer', () => {
		expect(suggestName('Triage my inbox')).toBe(suggestName('  triage my inbox '));
	});
	it('picks a label from keywords, or none', () => {
		expect(suggestLabel('Review pull requests')).toBe('Engineering');
		expect(suggestLabel('Do the thing')).toBe('');
	});
	it('builds instructions that stay inside the limits', () => {
		const d = draftFromAnswer('Research competitors and summarise them.');
		expect(d.name.length).toBeGreaterThan(0);
		expect(d.instructions).toContain('research competitors and summarise them.');
		expect(d.instructions.length).toBeLessThan(8000);
	});
	it('has no instructions for an empty answer', () => {
		expect(draftFromAnswer('  ').instructions).toBe('');
	});
	it('shortens long previews', () => {
		expect(previewText('x'.repeat(500)).length).toBe(221);
		expect(EXAMPLE_CHIPS.length).toBeGreaterThan(3);
	});
});
