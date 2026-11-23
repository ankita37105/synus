import { describe, it, expect, beforeEach } from 'vitest';
import { sidebarSections, SECTIONS_KEY } from '$lib/state/sidebar-sections.svelte';

beforeEach(() => {
	localStorage.clear();
	sidebarSections.collapsed = {};
});

describe('sidebar sections', () => {
	it('are open by default and the collapsed state is persisted', () => {
		expect(sidebarSections.isOpen('agents')).toBe(true);
		sidebarSections.toggle('agents');
		expect(sidebarSections.isOpen('agents')).toBe(false);
		expect(JSON.parse(localStorage.getItem(SECTIONS_KEY)!)).toEqual({ agents: true });
		sidebarSections.toggle('agents');
		expect(sidebarSections.isOpen('agents')).toBe(true);
	});
});
