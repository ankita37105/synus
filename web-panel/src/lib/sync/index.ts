// Public surface of the sync module.
export { SyncClient, createSyncClient, normalizeEvent } from './syncClient';
export type {
  ClientStores,
  SubAgentState,
  SyncClientOptions
} from './syncClient';
export { NexusDB, db } from './db';
export type {
  ConnectionStatus,
  HelloFrame,
  MessagePayload,
  StatusPayload,
  StoredMessage,
  SubAgentDeltaPayload,
  SyncEvent,
  SyncEventKind,
  ToolCallPayload
} from './types';
