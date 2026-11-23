-- vault.db — one file PER USER. Isolated chat history, sync log and RAG memory.
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;

CREATE TABLE IF NOT EXISTS threads(
  id         TEXT PRIMARY KEY,
  title      TEXT NOT NULL DEFAULT '',
  node_id    TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS messages(
  id         TEXT PRIMARY KEY,
  thread_id  TEXT NOT NULL,
  role       TEXT NOT NULL,          -- 'user' | 'assistant' | 'system'
  content    TEXT NOT NULL,
  task_id    TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  read_at    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_msg_thread ON messages(thread_id, created_at);

-- Append-only event log. seq_id is the sync cursor shared with web clients.
CREATE TABLE IF NOT EXISTS sync_events(
  seq_id     INTEGER PRIMARY KEY AUTOINCREMENT,
  thread_id  TEXT NOT NULL,
  kind       TEXT NOT NULL,          -- see docs/SYNUS-API.md "Live sync"
  payload    TEXT NOT NULL,          -- JSON
  created_at INTEGER NOT NULL
);

-- RAG memory: hybrid (vector + keyword) over chunked content.
CREATE TABLE IF NOT EXISTS chunks(
  id         TEXT PRIMARY KEY,
  thread_id  TEXT NOT NULL,
  body       TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
-- vec0 virtual table (sqlite-vec). 384 dims = all-MiniLM-L6-v2.
CREATE VIRTUAL TABLE IF NOT EXISTS vec_chunks USING vec0(embedding float[384]);
-- FTS5 BM25 keyword index.
CREATE VIRTUAL TABLE IF NOT EXISTS fts_chunks USING fts5(chunk_id, body);
