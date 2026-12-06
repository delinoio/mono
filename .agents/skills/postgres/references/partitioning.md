---
title: Table Partitioning Guide
description: Partition guide
tags: postgres, partitioning, range, list, pg_partman, data-retention
---

# Table Partitioning

Plan partitioning upfront for tables expected to grow large. Retrofitting later requires a migration.

## When to Partition

Partitioning benefits maintenance (vacuum, index builds) and data retention more than pure query speed.

| Table Type | Size Threshold | Row Threshold |
| --- | --- | --- |
| General tables | >100 GB (or >RAM) | >20M rows |
| Time-series / logs | >50 GB | >10M rows |

Use the lower thresholds for append-heavy, time-ordered data with retention needs (logs, events, audit trails, metrics).

## Range Partitioning (Most Common)

```sql
-- EXAMPLE
CREATE TABLE event (
  id BIGINT GENERATED ALWAYS AS IDENTITY,
  event_type TEXT NOT NULL,
  payload JSONB,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (id, created_at) -- Partition key MUST be part of PK
) PARTITION BY RANGE (created_at);

CREATE TABLE event_2026_01 PARTITION OF event
  FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');

CREATE TABLE event_2026_02 PARTITION OF event
  FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');

-- Insert a row into event_2026_01 with a fixed timestamp.
INSERT INTO event (event_type, created_at)
VALUES ('example', TIMESTAMPTZ '2026-01-15 12:00:00+00')
RETURNING tableoid::regclass AS partition;
```

## List Partitioning

Useful for partitioning by region, tenant, or category:

```sql
-- EXAMPLE
CREATE TABLE customer_order (
  id BIGINT GENERATED ALWAYS AS IDENTITY,
  region TEXT NOT NULL,
  total NUMERIC(10,2),
  PRIMARY KEY (id, region) -- Partition key MUST be part of PK
) PARTITION BY LIST (region);

CREATE TABLE customer_order_us PARTITION OF customer_order FOR VALUES IN ('us');
CREATE TABLE customer_order_eu PARTITION OF customer_order FOR VALUES IN ('eu');
CREATE TABLE customer_order_default PARTITION OF customer_order DEFAULT;  -- catches unmatched values
```

## Partition Management

- Use `pg_partman` (extension) to automate partition creation and cleanup.
- Use `DETACH PARTITION` to remove a partition while retaining it as a standalone table (e.g., for archiving).
- Use `DETACH PARTITION ... CONCURRENTLY` (PG 14+) to avoid `ACCESS EXCLUSIVE` locks on the parent table. Run it outside a transaction block. It cannot be used when the partitioned table has a default partition, even if you are detaching a different partition (PostgreSQL raises `cannot detach partitions concurrently when a default partition exists`). In that case use ordinary `DETACH PARTITION`, which works with a default partition but takes an `ACCESS EXCLUSIVE` lock on the parent table.
- Drop old partitions for data retention instead of `DELETE` to avoid vacuum overhead and bloat.
- Create future partitions ahead of time to avoid insert failures.
- **Always confirm with a human before detaching or dropping partitions.** These are destructive actions — detaching removes data from the partitioned table, and dropping permanently deletes the data.

This example uses the January partition from the range partitioning example above. Run detach and drop as separate steps, and do not run the drop until the detach is confirmed complete.

Step 1: detach. Run the statement outside a transaction block.

```sql
-- DESTRUCTIVE: confirm with a human before executing
ALTER TABLE event DETACH PARTITION event_2026_01 CONCURRENTLY;
```

`DETACH PARTITION ... CONCURRENTLY` uses two transactions. The first marks the partition as being detached and commits, and the second completes the detach. If the statement fails, is canceled or is interrupted between them, the partition stays attached to the parent in a detach-pending state. **If the statement returns an error, stop. Do not run the drop.** At most one partition of a partitioned table can be detach-pending at a time.

Step 2: confirm that the detach is complete. The query must return no row. A row with `inhdetachpending = true` means the detach is still pending, and a row with `inhdetachpending = false` means the partition is still attached.

```sql
SELECT inhdetachpending
FROM pg_inherits
WHERE inhparent = 'event'::regclass
  AND inhrelid = 'event_2026_01'::regclass;
```

If the detach is still pending, complete it with `FINALIZE` (outside a transaction block), then run the confirmation query again:

```sql
-- DESTRUCTIVE: confirm with a human before executing
ALTER TABLE event DETACH PARTITION event_2026_01 FINALIZE;
```

Step 3: drop. Run the drop only after the confirmation query returns no row and a human confirms the drop. Dropping permanently deletes the data.

```sql
-- DESTRUCTIVE: confirm with a human before executing
DROP TABLE event_2026_01;
```

## Guidelines & Limitations

- **Primary Keys**: Partition key columns MUST be included in the `PRIMARY KEY` and any `UNIQUE` constraints.
- **Global Uniqueness**: Global unique constraints on non-partition columns are NOT supported.
- **Indexes**: Indexes defined on the parent are automatically created on all partitions (and future ones).
- **Pruning**: Ensure queries filter by the partition key to enable "partition pruning" (skipping unrelated partitions).
