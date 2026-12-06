---
title: WAL and Checkpoint Operations
description: Write-ahead log internals, checkpoint tuning, durability guarantees, and WAL disk management
tags: postgres, wal, checkpoints, durability, crash-recovery, fsync, operations
---

# WAL and Checkpoint Operations

## WAL Fundamentals

Write-ahead logging flushes WAL records in `pg_wal/` before PostgreSQL writes the corresponding changes to data files. WAL segments are 16MB by default. At cluster initialization, `initdb --wal-segsize` can set another power-of-two size from 1MB to 1024MB. PostgreSQL can write WAL records for transactions that have yet to commit or that later roll back.

For an ordinary WAL-logged transaction with `fsync` enabled and the default `synchronous_commit = on`, PostgreSQL waits for the local WAL flush before it reports commit success. PostgreSQL can write the modified data pages later.

With `synchronous_commit = off` and `fsync` enabled, PostgreSQL can report commit success before the local WAL flush. If PostgreSQL crashes before that flush, it can lose recent acknowledged commits. With normal crash-safety settings, PostgreSQL replays WAL up to the last flushed record and recovers to a consistent state. Certain operations, including two-phase commit commands, still commit synchronously. [PostgreSQL WAL settings](https://www.postgresql.org/docs/current/runtime-config-wal.html#GUC-SYNCHRONOUS-COMMIT) · [Asynchronous commit](https://www.postgresql.org/docs/current/wal-async-commit.html)

**Never disable `fsync` in production.** Power loss with `fsync` disabled can cause unrecoverable data loss.

`wal_level`: `minimal` (crash recovery only), `replica` (default; replication + archiving), `logical` (logical replication).

## Dirty Pages and Checkpoints

A dirty page is modified in shared_buffers but not yet written to data files. A checkpoint flushes all dirty pages to disk and writes a checkpoint record to WAL; recovery only replays WAL since the last checkpoint.

- `checkpoint_timeout` (default 5 min) and `max_wal_size` (default 1GB) — checkpoint on whichever triggers first.
- `checkpoint_completion_target=0.9` spreads I/O over 90% of the interval; avoid spikes.
- In `pg_stat_checkpointer`, `num_timed` counts scheduled checkpoints, and `num_requested` counts requested checkpoints, including WAL-size triggers and manual SQL `CHECKPOINT` commands. A checkpoint can be skipped if the server has been idle since the last one. In PostgreSQL 17, `num_timed` includes skipped checkpoints and `num_requested` counts only performed ones. In PostgreSQL 18+, both counters include skipped checkpoints, and `num_done` counts only completed checkpoints. Do not use `num_timed + num_requested` as a count of completed checkpoints in PostgreSQL 18+.
- Consider increasing `max_wal_size` only when you have evidence of frequent WAL-triggered checkpoints, such as the PostgreSQL log message "checkpoints are occurring too frequently". Use the logs to identify the cause when `num_requested` rises.

## WAL Disk Management

Replication slots prevent WAL deletion even when standbys are offline — they can fill disk. WAL archiving failures also block recycling. `max_wal_size` is a *soft* limit; WAL can grow beyond it under heavy load.

WAL size: `SELECT count(*) AS files, pg_size_pretty(sum(size)) AS total FROM pg_ls_waldir();`

Slot lag: `SELECT slot_name, pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn) AS lag_bytes FROM pg_replication_slots;`

## Checkpoint Monitoring

PG17+ moved checkpoint stats from `pg_stat_bgwriter` to `pg_stat_checkpointer` and renamed columns.

PostgreSQL 17:

`SELECT num_timed, num_requested, write_time, sync_time, buffers_written FROM pg_stat_checkpointer;`

PostgreSQL 18+ (adds `num_done` for completed checkpoints):

`SELECT num_timed, num_requested, num_done, write_time, sync_time, buffers_written FROM pg_stat_checkpointer;`

In PostgreSQL 18+, `num_timed` and `num_requested` show why checkpoints were triggered, including skipped ones. `num_done` shows how many checkpoints finished. [pg_stat_checkpointer (PostgreSQL 18)](https://www.postgresql.org/docs/18/monitoring-stats.html#MONITORING-PG-STAT-CHECKPOINTER-VIEW)

To inspect write operations by I/O context on PostgreSQL 17+, run `SELECT context, writes FROM pg_stat_io WHERE backend_type = 'client backend' AND object = 'relation' ORDER BY context;` The query covers only `client backend` writes to permanent relations, excluding temporary relations and other backend types such as `autovacuum worker` and `background worker`. Read `context = 'normal'` for shared-buffer writes and `bulkread`, `bulkwrite`, and `vacuum` for ring-buffer I/O. PostgreSQL 18 can also return an `init` row. Use `sum(writes)` with the same filters for a total across contexts. PostgreSQL 17 removed the cluster-wide `buffers_backend` and `buffers_backend_fsync` counters from `pg_stat_bgwriter` in favor of similar metrics in `pg_stat_io`. In PostgreSQL 17, `writes` counts operations of size `op_bytes` (`BLCKSZ`, 8192 bytes by default). PostgreSQL 18 removed `op_bytes` and added `write_bytes` for the total bytes written.

## Crash Recovery

On crash, PostgreSQL replays WAL from the last checkpoint. Longer checkpoint intervals → more WAL to replay → longer recovery. Trade-off: frequent checkpoints (faster recovery, more I/O) vs infrequent (less I/O, slower recovery). For most workloads, `checkpoint_timeout=5min` and `max_wal_size` tuned to keep checkpoints time-based is the right balance.
