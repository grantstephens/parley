CREATE TABLE IF NOT EXISTS lists (
  id INTEGER PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  address TEXT NOT NULL,
  post_policy TEXT NOT NULL,
  non_member_policy TEXT NOT NULL,
  join_policy TEXT NOT NULL,
  default_mode TEXT NOT NULL,
  remote_images TEXT NOT NULL,
  archive_public INTEGER NOT NULL,
  max_attachment_bytes INTEGER NOT NULL,
  max_inline_bytes INTEGER NOT NULL,
  max_posts_per_sender_per_hour INTEGER NOT NULL,
  max_posts_per_list_per_hour INTEGER NOT NULL,
  subject_tag TEXT NOT NULL,
  privacy_notice TEXT NOT NULL DEFAULT '',
  notice_version INTEGER NOT NULL DEFAULT 0,
  digest_hour INTEGER NOT NULL DEFAULT 7,
  digest_weekday INTEGER NOT NULL DEFAULT 1,
  timezone TEXT NOT NULL DEFAULT 'Europe/London',
  held_days INTEGER NOT NULL DEFAULT 30,
  moderate_first_n INTEGER NOT NULL DEFAULT 0,
  allowed_modes TEXT NOT NULL DEFAULT 'all,daily,weekly,web_only',
  quote_trim_live INTEGER NOT NULL DEFAULT 0,
  last_mod_notice INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS lists_address ON lists (lower(address));

CREATE TABLE IF NOT EXISTS members (
  id INTEGER PRIMARY KEY,
  email TEXT NOT NULL,
  display_name TEXT NOT NULL,
  show_address INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS members_email ON members (lower(email));

CREATE TABLE IF NOT EXISTS subscriptions (
  list_id INTEGER NOT NULL REFERENCES lists(id),
  member_id INTEGER NOT NULL REFERENCES members(id),
  role TEXT NOT NULL,
  can_post INTEGER,
  mode TEXT NOT NULL,
  active INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'active',
  requested_at INTEGER,
  confirmed_at INTEGER,
  unsubscribed_at INTEGER,
  approved_at INTEGER,
  method TEXT NOT NULL DEFAULT 'admin_added',
  source_origin TEXT NOT NULL DEFAULT '',
  notice_version INTEGER NOT NULL DEFAULT 0,
  unsubscribe_reason TEXT NOT NULL DEFAULT '',
  digest_cursor INTEGER NOT NULL DEFAULT 0,
  consent_unverified INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (list_id, member_id)
);

CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY,
  list_id INTEGER NOT NULL REFERENCES lists(id),
  parent_id INTEGER REFERENCES messages(id),
  sender_member_id INTEGER,
  original_message_id TEXT NOT NULL,
  our_message_id TEXT NOT NULL,
  from_email TEXT NOT NULL,
  from_name TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL,
  body_text TEXT NOT NULL,
  body_html TEXT NOT NULL DEFAULT '',
  headers TEXT NOT NULL DEFAULT '[]',
  disposition TEXT NOT NULL,
  hold_reason TEXT NOT NULL DEFAULT '',
  aligned INTEGER NOT NULL DEFAULT 0,
  received_at INTEGER NOT NULL,
  seq INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS messages_original ON messages (list_id, original_message_id);
CREATE INDEX IF NOT EXISTS messages_seq ON messages (list_id, seq);
CREATE INDEX IF NOT EXISTS messages_ours ON messages (list_id, our_message_id);
CREATE INDEX IF NOT EXISTS messages_accepted ON messages (list_id, disposition, received_at);

CREATE TABLE IF NOT EXISTS attachments (
  id INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id),
  inline INTEGER NOT NULL,
  filename TEXT NOT NULL,
  content_type TEXT NOT NULL,
  content_id TEXT NOT NULL DEFAULT '',
  data BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS attachments_message ON attachments (message_id);

CREATE TABLE IF NOT EXISTS outbox (
  id TEXT PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id),
  member_id INTEGER NOT NULL,
  state TEXT NOT NULL,
  lease_until INTEGER NOT NULL DEFAULT 0,
  attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  provider_id TEXT NOT NULL DEFAULT '',
  provider_message_id TEXT NOT NULL DEFAULT '',
  finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS outbox_state ON outbox (state, lease_until);
CREATE INDEX IF NOT EXISTS messages_from ON messages (list_id, lower(from_email), received_at);
CREATE INDEX IF NOT EXISTS outbox_provider_message ON outbox (provider_message_id) WHERE provider_message_id != '';

CREATE TABLE IF NOT EXISTS suppressions (
  email TEXT PRIMARY KEY COLLATE NOCASE,
  reason TEXT NOT NULL,
  at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS outbox_provider ON outbox (provider_id) WHERE provider_id != '';
CREATE INDEX IF NOT EXISTS outbox_member_message ON outbox (member_id, message_id);

CREATE TABLE IF NOT EXISTS denied_senders (
  list_id INTEGER NOT NULL REFERENCES lists(id),
  email TEXT NOT NULL COLLATE NOCASE,
  at INTEGER NOT NULL,
  PRIMARY KEY (list_id, email)
);

CREATE TABLE IF NOT EXISTS sessions (
  id_hash TEXT PRIMARY KEY,
  member_id INTEGER NOT NULL REFERENCES members(id),
  csrf TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_member ON sessions (member_id);

-- A passkey is a public key the person's device holds the private half of.
-- credential is the library's JSON record of it (key, sign count, flags);
-- the store keeps it opaque and only indexes the credential id.
CREATE TABLE IF NOT EXISTS passkeys (
  id INTEGER PRIMARY KEY,
  member_id INTEGER NOT NULL REFERENCES members(id),
  credential_id BLOB NOT NULL UNIQUE,
  name TEXT NOT NULL,
  credential BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL DEFAULT 0,
  -- 'passkey' signs in by itself; 'security_key' is only ever a second step.
  kind TEXT NOT NULL DEFAULT 'passkey'
);
CREATE INDEX IF NOT EXISTS passkeys_member ON passkeys (member_id);

-- An authenticator app (RFC 6238). The secret is kept as it is: it has to be
-- read back to check a code. A row with confirmed_at = 0 is a setup in progress.
CREATE TABLE IF NOT EXISTS totp (
  member_id INTEGER PRIMARY KEY REFERENCES members(id),
  secret BLOB NOT NULL,
  confirmed_at INTEGER NOT NULL DEFAULT 0,
  last_step INTEGER NOT NULL DEFAULT 0
);

-- One-time codes for when the second step is out of reach. Only hashes are kept.
CREATE TABLE IF NOT EXISTS recovery_codes (
  id INTEGER PRIMARY KEY,
  member_id INTEGER NOT NULL REFERENCES members(id),
  code_hash TEXT NOT NULL,
  used_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS recovery_codes_member ON recovery_codes (member_id);

CREATE TABLE IF NOT EXISTS used_tokens (
  id TEXT PRIMARY KEY,
  expires_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS alt_addresses (
  email TEXT PRIMARY KEY COLLATE NOCASE,
  member_id INTEGER NOT NULL REFERENCES members(id),
  confirmed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS alt_member ON alt_addresses (member_id);

-- Instance-wide settings, key/value so later features (a custom stylesheet,
-- for instance) can join without another migration.
CREATE TABLE IF NOT EXISTS instance (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- The search index holds the subject and the text, not the From header's name:
-- a member's posts are shown under their chosen name, and search must not
-- reveal the real one.
CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(subject, body, content='messages', content_rowid='id');
CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body_text);
END;
CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, subject, body) VALUES ('delete', old.id, old.subject, old.body_text);
END;
CREATE TRIGGER IF NOT EXISTS messages_au AFTER UPDATE OF subject, body_text ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, subject, body) VALUES ('delete', old.id, old.subject, old.body_text);
  INSERT INTO messages_fts(rowid, subject, body) VALUES (new.id, new.subject, new.body_text);
END;
