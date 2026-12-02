// UI-side types for the bot-first shell (design system v2, Phase 0).
// Phase 1 moves the hub-backed parts into $lib/api/types.ts; until then the
// new components take these as props so they can be built and shown on /dev/kit.

/** Synus avatar motif: existing orb/square/blob/spark plus v2 shapes. No faces. */
export type BotShape = 'orb' | 'square' | 'blob' | 'spark' | 'diamond' | 'hex' | 'petal' | 'ring';
/** Index into the --av-1..--av-10 palette tokens. */
export type BotColor = 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10;
export type BotStatus = 'idle' | 'running' | 'waiting' | 'error' | 'offline';

export interface BotLook {
	shape: BotShape;
	color: BotColor;
}

export interface BotSummary {
	id: string;
	name: string;
	/** short role chip, e.g. "Engineering" */
	label?: string;
	look: BotLook;
	status: BotStatus;
	/** one-line last message preview */
	preview?: string;
	/** ISO time of the last message */
	lastAt?: string;
	unread?: number;
	pinned?: boolean;
	folderId?: string;
	/** where it runs: server name, "Auto" or "Cloud" */
	placement?: string;
	model?: string;
}

export interface BotFolder {
	id: string;
	name: string;
	collapsed?: boolean;
}

export interface ChannelSummary {
	id: string;
	name: string;
	members: BotSummary[];
	preview?: string;
	lastAt?: string;
	unread?: number;
}

export interface BotDetail extends BotSummary {
	instructions: string;
	notify: boolean;
	/** monthly spend in USD cents, for the cost chip */
	spendCents?: number;
	budgetCents?: number;
	memoryPolicy: 'shared+private' | 'private';
	reviewer: 'off' | 'review' | 'strict';
	rules?: string;
	allow?: string[];
	block?: string[];
	/** ISO time of the last settings change */
	updatedAt?: string;
}

export interface RoutineSchedule {
	/** 5-field cron */
	cron: string;
	tz?: string;
}

export interface RoutineRun {
	id: string;
	/** when it started (ISO) */
	at: string;
	/** "running" while the run is still going */
	outcome: 'quiet' | 'posted' | 'failed' | 'skipped' | 'running';
	summary?: string;
	kind?: 'scheduled' | 'test' | 'trigger';
	state?: 'running' | 'done';
	finishedAt?: string;
	taskId?: string;
	threadId?: string;
	triggerId?: string;
}

export interface RoutineTrigger {
	id: string;
	routineId: string;
	kind: 'webhook';
	name: string;
	/** last characters of the token, for recognising it in the list */
	tokenHint: string;
	hasSecret: boolean;
	enabled: boolean;
	perHour: number;
	lastFiredAt?: string;
}

/** A trigger just created: the full token and URL are only ever shown this once. */
export interface NewTrigger {
	trigger: RoutineTrigger;
	token: string;
	url: string;
}

export interface Routine {
	id: string;
	botId: string;
	name: string;
	instruction: string;
	schedules: RoutineSchedule[];
	enabled: boolean;
	createdBy: 'user' | 'bot';
	runs?: RoutineRun[];
	nextRunAt?: string;
	lastRunAt?: string;
	/** "Stay quiet unless something needs me" (the bot may end a run with [quiet]) */
	quiet?: boolean;
	triggers?: RoutineTrigger[];
	/** the hidden thread the runs live in */
	threadId?: string;
	/** set when this routine was made from a server cron job */
	legacyJobId?: string;
	createdAt?: string;
	updatedAt?: string;
}

/** One day of a bot's usage (GET /api/bots/{id}/usage). */
export interface BotUsageDay {
	day: string;
	requests: number;
	tokensIn: number;
	tokensOut: number;
}
export interface BotUsage {
	days: BotUsageDay[];
	total: { requests: number; tokensIn: number; tokensOut: number };
}

export interface ChoiceOption {
	/** stable value returned on pick */
	value: string;
	label: string;
	hint?: string;
	/** visual weight: "danger" for deny/destructive */
	tone?: 'default' | 'danger';
	/** accessible name when the label alone is too short (e.g. "Allow once: <what>") */
	ariaLabel?: string;
}

export type WorkState = 'queued' | 'running' | 'waiting' | 'done' | 'failed' | 'stopped';

export interface WorkItem {
	id: string;
	title: string;
	state: WorkState;
	/** e.g. "on first vps", "Cloud", "Agent 3" */
	where?: string;
	detail?: string;
	/** "± 11 files", "3 findings" */
	stats?: string;
	startedAt?: string;
	finishedAt?: string;
	actions?: { label: string; value: string; primary?: boolean }[];
}

export type SystemLineKind =
	| 'messaged'
	| 'message_from'
	| 'exchange'
	| 'routine_created'
	| 'routine_ran'
	| 'joined'
	| 'rollover'
	| 'note'
	/** Phase 3: a loop guard stopped bot-to-bot messages (`text` = the reason) */
	| 'guard'
	/** Phase 3: removed from the channel */
	| 'left'
	/** Phase 3: now leads the channel */
	| 'lead'
	/** a bot was auto-picked to answer an unaddressed channel message (`text` says why) */
	| 'picked';

export interface BotTemplate {
	id: string;
	name: string;
	description: string;
	look: BotLook;
	category?: string;
	author?: string;
	connectors?: string[];
	routines?: number;
}
