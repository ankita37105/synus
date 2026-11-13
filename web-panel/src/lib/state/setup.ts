// First-run setup steps, shared by the checklist card and the sidebar chip.
import type { SectionId } from '$lib/components/settings/registry';

export interface SetupStep {
	id: 'key' | 'server' | 'agent';
	label: string;
	section: SectionId;
	/** old-style link, still valid (it redirects) and intercepted into the overlay */
	href: string;
	done: boolean;
	optional: boolean;
}

// A model key is enough to start (it can run on Synus without a server), so the server is optional.
export function setupSteps(s: { key: boolean; server: boolean; agent: boolean }): SetupStep[] {
	return [
		{ id: 'key', label: 'Add a model key', section: 'models', href: '/settings/models', done: s.key, optional: false },
		{ id: 'server', label: 'Connect a server', section: 'servers', href: '/settings/servers', done: s.server, optional: true },
		{ id: 'agent', label: 'Name your agent', section: 'general', href: '/settings/account', done: s.agent, optional: false }
	];
}

export const setupComplete = (steps: SetupStep[]) => steps.every((i) => i.done || i.optional);
export const firstIncomplete = (steps: SetupStep[]) => steps.find((i) => !i.done);
