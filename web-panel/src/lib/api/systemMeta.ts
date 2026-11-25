import type { Message } from './types';
import { parseMeta, type MessageMeta } from './channels';
import { routineMeta, type RoutineMeta } from './routines';

/**
 * The one reader of a system message's Meta. Every system line has a `line` discriminator
 * (bot messaging: messaged, message_from, exchange, guard, joined, left, lead; routines:
 * routine_created, routine_ran). Old routine rows have only `type` and are still read.
 * The two kinds are disjoint, so a line renders as exactly one of them or as plain text.
 */
export type SystemMeta = { kind: 'bot'; meta: MessageMeta } | { kind: 'routine'; meta: RoutineMeta };

export function systemMetaOf(m: Pick<Message, 'role' | 'meta'>): SystemMeta | null {
	if (m.role !== 'system') return null;
	const routine = routineMeta(m.meta);
	if (routine) return { kind: 'routine', meta: routine };
	const bot = parseMeta(m.meta);
	return bot ? { kind: 'bot', meta: bot } : null;
}
