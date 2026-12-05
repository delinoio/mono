---
title: PostgreSQL Schema Design
description: Schema design guide
tags: postgres, schema, primary-keys, data-types, foreign-keys, naming
---

# Schema Design

## Primary Keys

A new Mono entity has exactly one default primary key: a UUID v7 in a `uuid` column. Define the column as `id uuid PRIMARY KEY`. This follows Mono's UUID v7 default for new persisted entities. [Mono repository defaults](../../../../docs/repository-defaults.md#default-technology-choices)

- PostgreSQL 17: generate the ID in Go with `uuidv7.NewString()` from `go/uuidv7` and supply it when you insert the row. [PostgreSQL 17 UUID type](https://www.postgresql.org/docs/17/datatype-uuid.html)
- PostgreSQL 18 or later: you can instead use the built-in `uuidv7()` as the column default. [PostgreSQL 18 UUID functions](https://www.postgresql.org/docs/18/functions-uuid.html)

```sql
-- PostgreSQL 17: the application supplies the UUID v7 (go/uuidv7).
CREATE TABLE user_account (
  id uuid PRIMARY KEY,
  email TEXT NOT NULL UNIQUE
);
```

```sql
-- PostgreSQL 18 or later: the database can supply it.
CREATE TABLE user_account (
  id uuid PRIMARY KEY DEFAULT uuidv7(),
  email TEXT NOT NULL UNIQUE
);
```

Avoid random UUIDs (UUIDv4) as primary keys: they cause index fragmentation. UUID v7 values are time-ordered, so they avoid that problem.

### Exception: BIGINT identity

Use `BIGINT GENERATED ALWAYS AS IDENTITY` only when a documented compatibility, storage, protocol, or product reason requires an integer key. State that reason in the owning contract. A foreign key must have the same type as the key it references, so a `BIGINT` FK is only for an integer-key exception:

```sql
CREATE TABLE legacy_counter (
  id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  label TEXT NOT NULL
);
```

UUIDs are larger than a `BIGINT` (16 vs 8 bytes), which costs some index size and join speed. That cost is accepted for the default.

## Data Types

| Use | Avoid |
| --- | --- |
| `TEXT`, `VARCHAR` | Extension-specific types |
| `JSONB` | Custom ENUMs (use CHECK instead) |
| `TIMESTAMPTZ` | `TIMESTAMP` without time zone |
| `BIGINT`, `INTEGER` | Platform-specific types |

Prefer CHECK constraints over ENUM types — they're easier to modify:

```sql
CREATE TABLE customer_order (
  id uuid PRIMARY KEY,
  status TEXT NOT NULL CHECK (status IN ('pending', 'shipped', 'delivered'))
);
```

## Foreign Keys

- Always index FK columns (PostgreSQL does not auto-create these)
- Avoid circular FK dependencies
- Suggestion: use `ON DELETE CASCADE` or `ON DELETE SET NULL` explicitly

```sql
CREATE TABLE customer_order (
  id uuid PRIMARY KEY,
  customer_id uuid NOT NULL REFERENCES customer(id) ON DELETE CASCADE
);
CREATE INDEX customer_order_customer_id_idx ON customer_order (customer_id);
```

## Naming Conventions

- Tables: singular snake_case (`user_account`, `order_item`)
- Columns: singular snake_case (`created_at`, `user_id`)
- Indexes: `{table}_{column}_idx`
- Constraints: `{table}_{column}_{type}` (e.g., `order_status_check`)

## General Guidelines

- Add `NOT NULL` to as many columns as possible
- Add `created_at TIMESTAMPTZ DEFAULT NOW()` to all tables
- Use `uuid` (UUID v7) for IDs and foreign keys by default, even on small tables; use `BIGINT` only for a documented integer-key exception, and give a foreign key the same type as the key it references
- Keep tables normalized; denormalize only for proven hot read paths
