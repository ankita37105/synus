-- +goose Up
-- Shared memory (docs/autonomy-contract.md 7.1): one user-scoped brain across
-- all servers/agents, a temporal knowledge graph and live notes boards.
-- Times are unix ms (bigint). A memory/edge is current while valid_to IS NULL.
-- embedding: halfvec(384) (same format as memory_chunks, internal/embed
-- all-MiniLM-L6-v2) + HNSW when pgvector >= 0.7 can be used, else bytea
-- little-endian float32 scored in Go. Added by the DO block below so a missing
-- extension or privilege never fails the migration.
CREATE TABLE memories (
  id            text     PRIMARY KEY,
  user_id       text     NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id    text     NOT NULL DEFAULT '',
  thread_id     text     NOT NULL DEFAULT '',
  node_id       text     NOT NULL DEFAULT '',
  agent_id      text     NOT NULL DEFAULT '',
  task_id       text     NOT NULL DEFAULT '',
  session_id    text     NOT NULL DEFAULT '',
  kind          text     NOT NULL,
  text          text     NOT NULL,
  text_hash     text     NOT NULL,
  tags          jsonb    NOT NULL DEFAULT '[]',
  importance    smallint NOT NULL DEFAULT 3 CHECK (importance BETWEEN 1 AND 5),
  source        text     NOT NULL DEFAULT '',
  valid_from    bigint   NOT NULL,
  valid_to      bigint,
  superseded_by text     NOT NULL DEFAULT '',
  created_at    bigint   NOT NULL,
  updated_at    bigint   NOT NULL,
  embed_model   text     NOT NULL DEFAULT '',
  emb_skip      boolean  NOT NULL DEFAULT false,
  tsv           tsvector GENERATED ALWAYS AS (to_tsvector('simple', text)) STORED
);
-- Dedup: one CURRENT memory per (user, normalised text hash).
CREATE UNIQUE INDEX memories_current_hash_idx ON memories (user_id, text_hash) WHERE valid_to IS NULL;
CREATE INDEX memories_user_updated_idx ON memories (user_id, updated_at DESC);
CREATE INDEX memories_tsv_gin_idx ON memories USING gin (tsv);
CREATE INDEX memories_needs_emb_idx ON memories (created_at) WHERE valid_to IS NULL;
CREATE INDEX memories_superseded_by_idx ON memories (user_id, superseded_by) WHERE superseded_by <> '';
CREATE INDEX memories_thread_idx ON memories (user_id, thread_id) WHERE thread_id <> '';

-- +goose StatementBegin
DO $$
DECLARE ver text;
BEGIN
  BEGIN
    CREATE EXTENSION IF NOT EXISTS vector;
  EXCEPTION WHEN OTHERS THEN
    RAISE NOTICE 'pgvector unavailable for memories (%), using bytea embeddings', SQLERRM;
  END;
  SELECT extversion INTO ver FROM pg_extension WHERE extname = 'vector';
  IF ver IS NOT NULL AND string_to_array(split_part(ver, '-', 1), '.')::int[] >= ARRAY[0, 7] THEN
    BEGIN
      EXECUTE 'ALTER TABLE memories ADD COLUMN embedding halfvec(384)';
      EXECUTE 'CREATE INDEX memories_embedding_hnsw_idx ON memories
               USING hnsw (embedding halfvec_cosine_ops) WITH (m = 16, ef_construction = 64)';
      RETURN;
    EXCEPTION WHEN OTHERS THEN
      RAISE NOTICE 'halfvec embedding column failed (%), using bytea', SQLERRM;
    END;
  END IF;
  ALTER TABLE memories ADD COLUMN embedding bytea;
END
$$;
-- +goose StatementEnd

CREATE TABLE mem_entities (
  id         text   PRIMARY KEY,
  user_id    text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       text   NOT NULL,
  name_key   text   NOT NULL,
  type       text   NOT NULL DEFAULT '',
  aliases    jsonb  NOT NULL DEFAULT '[]',
  summary    text   NOT NULL DEFAULT '',
  summary_memory_id text NOT NULL DEFAULT '', -- memory the summary came from
  updated_at bigint NOT NULL,
  UNIQUE (user_id, type, name_key)
);
CREATE INDEX mem_entities_user_updated_idx ON mem_entities (user_id, updated_at DESC);

CREATE TABLE mem_edges (
  id         text   PRIMARY KEY,
  user_id    text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  src        text   NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  dst        text   NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  rel        text   NOT NULL,
  memory_id  text   NOT NULL DEFAULT '',
  valid_from bigint NOT NULL,
  valid_to   bigint,
  created_at bigint NOT NULL
);
CREATE INDEX mem_edges_src_idx ON mem_edges (src);
CREATE INDEX mem_edges_dst_idx ON mem_edges (dst);
CREATE INDEX mem_edges_memory_idx ON mem_edges (user_id, memory_id);
CREATE UNIQUE INDEX mem_edges_current_idx ON mem_edges (user_id, src, dst, rel) WHERE valid_to IS NULL;

CREATE TABLE mem_mentions (
  memory_id text NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
  entity_id text NOT NULL REFERENCES mem_entities(id) ON DELETE CASCADE,
  user_id   text NOT NULL,
  PRIMARY KEY (memory_id, entity_id)
);
CREATE INDEX mem_mentions_entity_idx ON mem_mentions (entity_id);

CREATE TABLE notes (
  id         text   PRIMARY KEY,
  user_id    text   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  board_id   text   NOT NULL,
  author     text   NOT NULL DEFAULT '',
  author_kind text  NOT NULL DEFAULT 'agent', -- agent | user
  text       text   NOT NULL,
  created_at bigint NOT NULL,
  ord        bigint GENERATED ALWAYS AS IDENTITY
);
CREATE INDEX notes_board_idx ON notes (user_id, board_id, created_at DESC);

-- +goose Down
DROP TABLE notes;
DROP TABLE mem_mentions;
DROP TABLE mem_edges;
DROP TABLE mem_entities;
DROP TABLE memories;
