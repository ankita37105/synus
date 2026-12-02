import { describe, expect, it } from 'vitest';
import { newBotBody, randomLook, usableModelDraft, validateNewBot } from './NewBotDialog.svelte';

describe('validateNewBot', () => {
	it('needs a name', () => {
		expect(validateNewBot('', '', '')).toMatch(/name/i);
		expect(validateNewBot('   ', '', '')).toMatch(/name/i);
	});
	it('caps name, label and instructions', () => {
		expect(validateNewBot('x'.repeat(41), '', '')).toMatch(/40/);
		expect(validateNewBot('x'.repeat(40), '', '')).toBeNull();
		expect(validateNewBot('Atlas', 'y'.repeat(25), '')).toMatch(/24/);
		expect(validateNewBot('Atlas', 'y'.repeat(24), '')).toBeNull();
		expect(validateNewBot('Atlas', '', 'z'.repeat(8001))).toMatch(/8,000/);
		expect(validateNewBot('Atlas', '', 'z'.repeat(8000))).toBeNull();
	});
	it('trims before counting', () => {
		expect(validateNewBot('  Atlas  ', '  ', '')).toBeNull();
	});
});

describe('randomLook', () => {
	it('stays inside the palette and shape list', () => {
		for (const r of [0, 0.5, 0.999999]) {
			const l = randomLook(() => r);
			expect(l.color).toBeGreaterThanOrEqual(1);
			expect(l.color).toBeLessThanOrEqual(10);
			expect(typeof l.shape).toBe('string');
		}
	});
});

describe('newBotBody', () => {
	it('maps the form to the wire', () => {
		expect(
			newBotBody({ name: ' Atlas ', label: ' R ', instructions: ' do x ', look: { shape: 'hex', color: 3 } }, 'f1')
		).toEqual({ name: 'Atlas', label: 'R', instructions: 'do x', avatar: { shape: 'hex', color: 3 }, folder_id: 'f1' });
	});
	it('defaults to no folder', () => {
		expect(newBotBody({ name: 'A', label: '', instructions: '', look: { shape: 'orb', color: 1 } }).folder_id).toBeNull();
	});
});

describe('usableModelDraft', () => {
	const ok = { name: ' Juniper ', label: 'Inbox', instructions: 'Triage mail.', shape: 'hex', color: 5 };
	it('accepts a good draft and trims it', () => {
		expect(usableModelDraft(ok)).toMatchObject({ name: 'Juniper', look: { shape: 'hex', color: 5 } });
	});
	it('rejects anything that does not fit the form', () => {
		expect(usableModelDraft(null)).toBeNull();
		expect(usableModelDraft({ ...ok, shape: 'cube' })).toBeNull();
		expect(usableModelDraft({ ...ok, color: 11 })).toBeNull();
		expect(usableModelDraft({ ...ok, name: '  ' })).toBeNull();
		expect(usableModelDraft({ ...ok, label: 'y'.repeat(25) })).toBeNull();
	});
});
