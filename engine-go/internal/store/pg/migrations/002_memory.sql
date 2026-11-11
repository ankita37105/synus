-- +goose Up
-- RAG memory: generated tsvector. The optional embedding halfvec(384)
-- (all-MiniLM-L6-v2) column + HNSW index are added by vector.go on Open when
-- pgvector is available. Without it memory is full-text only.
CREATE TABLE memory_chunks (
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  id         text        NOT NULL,
  thread_id  text        NOT NULL,
  body       text        NOT NULL,
  tsv        tsvector GENERATED ALWAYS AS (to_tsvector('simple', body)) STORED,
  created_at timestamptz NOT NULL DEFAULT now(),
  ord        bigint GENERATED ALWAYS AS IDENTITY,
  PRIMARY KEY (user_id, id)
);

-- user_id-leading btree: tenant filter, DeleteThread, per-user maintenance.
CREATE INDEX memory_chunks_user_thread_idx ON memory_chunks (user_id, thread_id);

-- Keyword half.
CREATE INDEX memory_chunks_tsv_gin_idx ON memory_chunks USING gin (tsv);

-- +goose Down
DROP TABLE memory_chunks;
