// Sync types: re-exported from the API contract plus client-side state shapes.
export type {
	SyncEvent,
	SyncKind,
	StepPayload,
	DeltaPayload,
	SubagentPayload,
	ApprovalPayload,
	NodeStatusPayload,
	SecretAckPayload
} from '$lib/api/types';

export type ConnectionStatus = 'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed';

/** An event as persisted in IndexedDB (created_at normalised to epoch ms). */
export interface StoredEvent {
	seqId: number;
	threadId: string;
	kind: import('$lib/api/types').SyncKind;
	payload: unknown;
	createdAt: number;
}
