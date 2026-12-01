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
  notice_version INTEGER NOT NULL DEFAULT 0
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
  received_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS messages_original ON messages (list_id, original_message_id);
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
  provider_message_id TEXT NOT NULL DEFAULT ''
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
