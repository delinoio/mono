-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
CREATE TABLE lino_memories (
    owner_id text NOT NULL CHECK (owner_id <> ''),
    memory_id uuid NOT NULL,
    generated boolean NOT NULL,
    title text NOT NULL,
    original text NOT NULL,
    user_note text NOT NULL,
    inference text NOT NULL DEFAULT '',
    source_url text NOT NULL,
    file_name text NOT NULL,
    mime_type text NOT NULL,
    content bytea NOT NULL CHECK (octet_length(content) <= 16777216),
    excerpt text NOT NULL,
    extracted_text text NOT NULL CHECK (octet_length(extracted_text) <= 8192),
    link_text text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (owner_id, memory_id)
);

CREATE INDEX lino_memories_recent ON lino_memories (owner_id, created_at DESC, memory_id DESC);

-- Erase both references on deletion but keep the key to reject delayed retries.
CREATE TABLE lino_memory_receipts (
    owner_id text NOT NULL,
    generated boolean NOT NULL,
    request_digest bytea NOT NULL,
    memory_id uuid,
    payload_digest bytea,
    PRIMARY KEY (owner_id, generated, request_digest),
    UNIQUE (owner_id, memory_id),
    FOREIGN KEY (owner_id, memory_id) REFERENCES lino_memories (owner_id, memory_id),
    CHECK ((memory_id IS NULL) = (payload_digest IS NULL))
);

CREATE TABLE lino_memory_links (
    owner_id text NOT NULL,
    first_id uuid NOT NULL,
    second_id uuid NOT NULL,
    PRIMARY KEY (owner_id, first_id, second_id),
    CHECK (first_id < second_id),
    FOREIGN KEY (owner_id, first_id) REFERENCES lino_memories (owner_id, memory_id) ON DELETE CASCADE,
    FOREIGN KEY (owner_id, second_id) REFERENCES lino_memories (owner_id, memory_id) ON DELETE CASCADE
);

CREATE INDEX lino_memory_links_second ON lino_memory_links (owner_id, second_id);
