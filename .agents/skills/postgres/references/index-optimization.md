---
title: Index Optimization Queries
description: Index audit queries
tags: postgres, indexes, unused-indexes, duplicate-indexes, invalid-indexes, bloat, HOT, write-amplification, planner-tuning, optimization
---

# Index Optimization

## Identify Unused Indexes

Check when PostgreSQL last reset statistics for the current database:

```sql
SELECT stats_reset
FROM pg_catalog.pg_stat_database
WHERE datname = current_database();
```

This timestamp covers only the database-wide reset. It does not show how long
one index has been observed. `pg_stat_reset_single_table_counters(oid)` can
reset the counters of a single table or index without changing this timestamp,
and an index created after the last reset has been observed only since its
creation. `pg_stat_user_indexes` has no per-index reset timestamp. On
PostgreSQL 16 and later, `last_idx_scan` shows the time of the last scan of an
index. A non-null value proves that the index was used. A null value does not
show when observation of the index began.

Interpret `idx_scan = 0` only after observing a representative workload for
the index itself. If a reset of the index, its table or the whole database is
known or possible, or the index is newer than the last reset, do not treat the
zero as evidence of non-use. Wait for a fresh representative observation period
after the reset or index creation, and then check `idx_scan` and
`last_idx_scan` again.

Query to find indexes with zero scans:

```sql
SELECT
   s.schemaname,
   s.relname AS table_name,
   s.indexrelname AS index_name,
   pg_size_pretty(pg_relation_size(s.indexrelid)) AS index_size
 FROM pg_catalog.pg_stat_user_indexes s
 JOIN pg_catalog.pg_index i ON s.indexrelid = i.indexrelid
 WHERE s.idx_scan = 0
   AND 0 <> ALL (i.indkey)       -- exclude expression indexes
   AND NOT i.indisunique          -- exclude UNIQUE indexes
   AND NOT EXISTS (               -- exclude constraint-backing indexes
     SELECT 1 FROM pg_catalog.pg_constraint c
     WHERE c.conindid = s.indexrelid
   )
 ORDER BY pg_relation_size(s.indexrelid) DESC;
```

## Identify Duplicate Indexes

Indexes with identical definitions (after normalizing names) on the same table are duplicates:

Render each index name as a SQL identifier to match quoted names exactly. Keep the full definition if the prefix does not match.

```sql
WITH index_definitions AS (
  SELECT
    schemaname,
    tablename,
    indexname,
    indexdef,
    format('%I', indexname) AS quoted_indexname,
    CASE WHEN starts_with(indexdef, 'CREATE UNIQUE INDEX ')
      THEN 'CREATE UNIQUE INDEX '
      ELSE 'CREATE INDEX '
    END AS create_prefix
  FROM pg_indexes
  WHERE schemaname NOT IN ('pg_catalog', 'information_schema')
)
SELECT
  schemaname || '.' || tablename AS table,
  array_agg(indexname) AS duplicate_indexes,
  pg_size_pretty(sum(pg_relation_size(format('%I.%I', schemaname, indexname)::regclass))) AS total_size
FROM index_definitions
GROUP BY schemaname, tablename,
  CASE WHEN starts_with(indexdef, create_prefix || quoted_indexname || ' ON ')
    THEN overlay(indexdef PLACING '' FROM length(create_prefix) + 1 FOR length(quoted_indexname) + 1)
    ELSE indexdef
  END
HAVING count(*) > 1;
```

> **Warning:** Confirm with a human before dropping duplicate indexes. Some "duplicates" differ in practical use (operator classes, collations, predicates, sort order) and may be required for critical workloads.

## Identify Invalid Indexes

Failed `CREATE INDEX CONCURRENTLY` builds can leave indexes with `indisvalid = false`. The query planner ignores these indexes. Check `indisready` to determine write maintenance.

- When `indisready = false`, PostgreSQL skips the index during inserts and updates. This can occur when the initial build fails.
- When `indisready = true`, PostgreSQL maintains the index for applicable inserts and updates. An invalid unique index in this state can still enforce uniqueness.

`CREATE INDEX CONCURRENTLY IF NOT EXISTS` silently succeeds if an invalid index already exists — always check and drop before retrying.

```sql
SELECT s.indexrelname, i.indisready
FROM pg_stat_user_indexes s
JOIN pg_index i ON s.indexrelid = i.indexrelid
WHERE NOT i.indisvalid;
```

> **Warning:** Confirm with a human before dropping invalid indexes. Validate index health and workload impact first, then drop/rebuild during a controlled window.

## Per-table Index Count Guidelines

| Index Count | Recommendation                              |
| ----------- | ------------------------------------------- |
| <5          | Normal                                      |
| 5-10        | Review for unused/duplicates                |
| >10         | Audit required - significant write overhead |

```sql
SELECT schemaname, relname AS table, count(*) as index_count
FROM pg_stat_user_indexes
GROUP BY schemaname, relname
ORDER BY count(*) DESC;
```

## Index Bloat Detection

VACUUM removes dead tuples but does **not** reclaim empty index page space — only `REINDEX` or `pg_repack` compacts pages.
Detect with `pgstattuple`:

```sql
CREATE EXTENSION IF NOT EXISTS pgstattuple;
SELECT avg_leaf_density FROM pgstatindex('my_index');
```

Below 70% = significant bloat, healthy = 80-90%+. Remediation: `REINDEX CONCURRENTLY` (PG 12+) for index-only bloat; `pg_repack` for table+index (requires PK and ~2x disk space).

## HOT Update Monitoring

HOT updates skip all index maintenance when no indexed column value changes and free space exists on the same heap page. Target >90% on frequently updated tables.

```sql
SELECT relname, round(100.0 * n_tup_hot_upd / nullif(n_tup_upd, 0), 1) AS hot_pct
FROM pg_stat_user_tables WHERE n_tup_upd > 0 ORDER BY n_tup_upd DESC;
```

**Key levers:** set `fillfactor = 70-80` on write-heavy tables, never index frequently-updated columns (`status`, `updated_at`) unless query-critical, use partial indexes to reduce scope. PG 16+: BRIN indexes excluded from HOT eligibility checks.

## Write Amplification

Each additional index adds write-path overhead because every INSERT/UPDATE/DELETE must maintain more index entries. In a [Percona PG 17.4 over-indexing benchmark](https://www.percona.com/blog/benchmarking-postgresql-the-hidden-cost-of-over-indexing/), moving from 7 to 39 indexes showed a **58% throughput drop**.

To reduce WAL volume from this extra write activity, enable `wal_compression` (available before PG 15; `lz4` and `zstd` options are PG 15+). Tune `max_wal_size` separately to reduce checkpoint frequency under sustained write load.

## Planner Tuning

- **SSD storage:** `random_page_cost = 1.1` (default 4.0 assumes spinning disk)
- **effective_cache_size:** ~75% of total RAM
- **Correlated columns:** `CREATE STATISTICS (dependencies, ndistinct, mcv)` then ANALYZE
- **Skewed distributions:** `ALTER TABLE ... ALTER COLUMN ... SET STATISTICS 500-1000`
