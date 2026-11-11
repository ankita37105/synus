-- +goose Up
-- Server-side sessions, per-user admin/suspension flags, admin metadata and
-- platform announcements (the accountstore.Store contract used by httpapi).

CREATE TABLE sessions (
  id         text PRIMARY KEY,
  user_id    text        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_agent text        NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  last_seen  timestamptz NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions (user_id, last_seen DESC);

CREATE TABLE user_flags (
  user_id      text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  is_admin     boolean NOT NULL DEFAULT false,
  suspended_at timestamptz                      -- NULL = not suspended
);

-- Key/value markers, e.g. admin_bootstrapped (set once, never re-promotes).
CREATE TABLE admin_meta (
  k text PRIMARY KEY,
  v text NOT NULL
);

CREATE TABLE announcements (
  id         text PRIMARY KEY,
  title      text        NOT NULL,
  body       text        NOT NULL,
  level      text        NOT NULL CHECK (level IN ('info', 'warn')),
  active     boolean     NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);
CREATE INDEX announcements_created_idx ON announcements (created_at DESC);

-- +goose Down
DROP TABLE announcements;
DROP TABLE admin_meta;
DROP TABLE user_flags;
DROP TABLE sessions;
