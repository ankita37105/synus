// Settings sections. Every section is its own file under ./sections and is loaded lazily,
// so later work only edits the section it owns.
import type { Component } from 'svelte';
import type { IconName } from '../Icon.svelte';

export const SECTION_IDS = [
	'general',
	'security',
	'models',
	'servers',
	'connectors',
	'permissions',
	'vault',
	'advanced'
] as const;
export type SectionId = (typeof SECTION_IDS)[number];

export interface SectionDef {
	id: SectionId;
	label: string;
	/** short line under the title */
	blurb: string;
	icon: IconName;
	group: string;
	load: () => Promise<{ default: Component }>;
}

export const SECTIONS: SectionDef[] = [
	{
		id: 'general',
		label: 'General',
		blurb: 'Your profile, appearance and agent.',
		icon: 'user',
		group: 'Account',
		load: () => import('./sections/GeneralSection.svelte')
	},
	{
		id: 'security',
		label: 'Security',
		blurb: 'Devices that are signed in, and how your account is protected.',
		icon: 'shield',
		group: 'Account',
		load: () => import('./sections/SecuritySection.svelte')
	},
	{
		id: 'models',
		label: 'Models',
		blurb: 'The model keys your agent can use.',
		icon: 'cpu',
		group: 'Agent',
		load: () => import('./sections/ModelsSection.svelte')
	},
	{
		id: 'servers',
		label: 'Servers',
		blurb: 'The machines your agent works on.',
		icon: 'server',
		group: 'Agent',
		load: () => import('./sections/ServersSection.svelte')
	},
	{
		id: 'connectors',
		label: 'Connectors',
		blurb: 'Accounts and tools your agent can use.',
		icon: 'plug',
		group: 'Agent',
		load: () => import('./sections/ConnectorsSection.svelte')
	},
	{
		id: 'permissions',
		label: 'Permissions',
		blurb: 'Decide what your agent may do on its own.',
		icon: 'sliders',
		group: 'Agent',
		load: () => import('./sections/PermissionsSection.svelte')
	},
	{
		id: 'vault',
		label: 'Vault',
		blurb: 'Logins and keys only you and your servers can read.',
		icon: 'lock',
		group: 'Data',
		load: () => import('./sections/VaultSection.svelte')
	},
	{
		id: 'advanced',
		label: 'Advanced',
		blurb: 'Export your data and manage your account.',
		icon: 'terminal',
		group: 'Data',
		load: () => import('./sections/AdvancedSection.svelte')
	}
];

export function isSectionId(v: unknown): v is SectionId {
	return typeof v === 'string' && (SECTION_IDS as readonly string[]).includes(v);
}

export function sectionDef(id: SectionId): SectionDef {
	return SECTIONS.find((s) => s.id === id) ?? SECTIONS[0]!;
}

/** Sections grouped for the nav, in registry order. */
export function sectionGroups(): { label: string; items: SectionDef[] }[] {
	const out: { label: string; items: SectionDef[] }[] = [];
	for (const s of SECTIONS) {
		let g = out.find((x) => x.label === s.group);
		if (!g) out.push((g = { label: s.group, items: [] }));
		g.items.push(s);
	}
	return out;
}
