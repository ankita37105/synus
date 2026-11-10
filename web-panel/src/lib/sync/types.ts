// Shared sync types — the client mirror of engine-go/internal/contracts.
// The hub appends every message / tool-call / sub-agent event to `sync_events`
// keyed by an autoincrement seq_id; clients replay from last_seen_seq_id then
// stream live. These types describe that wire contract on the browser side.

export type SyncEventKind = 'message' | 'tool_call' | 'subagent_delta' | 'status';

/** A single replayable event, normalised from the hub's JSON. */
export interface SyncEvent<P = unknown> {
  seqId: number;
  threadId: string;
  kind: SyncEventKind;
  payload: P;
  createdAt: number; // epoch ms
}

/** Payload for kind === 'message'. Mirrors contracts.Message. */
export interface MessagePayload {
  id: string;
  threadId: string;
  role: 'user' | 'assistant' | 'system' | 'subagent';
  content: string;
  createdAt: number; // epoch ms
}

/** Payload for kind === 'tool_call'. */
export interface ToolCallPayload {
  id: string;
  threadId: string;
  name: string;
  args?: unknown;
  result?: unknown;
  status: 'start' | 'ok' | 'error';
}

/** Payload for kind === 'subagent_delta' — incremental DAG-node progress. */
export interface SubAgentDeltaPayload {
  nodeId: string;
  threadId: string;
  name: string;
  model?: string;
  status: 'running' | 'done' | 'error';
  delta?: string; // appended output text
  summary?: string;
}

/** Payload for kind === 'status' — thread/connection level status. */
export interface StatusPayload {
  threadId: string;
  state: 'idle' | 'thinking' | 'streaming' | 'error';
  detail?: string;
}

/** A message row as persisted in IndexedDB. */
export interface StoredMessage {
  id: string;
  threadId: string;
  role: MessagePayload['role'];
  content: string;
  createdAt: number;
  seqId: number;
  /** delivery state for optimistic local echoes */
  pending?: 0 | 1;
  failed?: 0 | 1;
}

export type ConnectionStatus = 'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed';

/** First frame a client sends after the socket opens. */
export interface HelloFrame {
  last_seq_id: number;
}
