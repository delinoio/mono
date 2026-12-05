---
title: Replication
description: Streaming replication, replication slots, synchronous commit levels, failover, and standby management
tags: postgres, replication, streaming, slots, synchronous, failover, standby, operations
---

# Replication

## Streaming Replication for followers

Use physical (byte-for-byte) replication via WAL stream from primary to standbys. Standbys are read-only (hot standby) and require the same PostgreSQL major version and architecture as the primary. Use the same minor version when possible.

If the primary recycles WAL before the standby receives it, the standby can catch up through a working `restore_command` when an accessible WAL archive contains the complete sequence needed to bridge the gap. The standby can resume streaming once the primary can supply the next WAL. Reinitialize the standby from a new base backup (for example, with `pg_basebackup`) only if a required WAL segment cannot be recovered from any available source. [PostgreSQL standby operation](https://www.postgresql.org/docs/18/warm-standby.html#STANDBY-SERVER-OPERATION)

## Replication Slots

Postgres supports physical slots (streaming) and logical slots (logical replication). Slots can retain WAL in `pg_wal/` while a standby is offline. By default, `max_slot_wal_keep_size` is `-1`, which imposes no limit on WAL retention by slots and can lead to disk exhaustion. With a finite limit, PostgreSQL may remove required WAL at a checkpoint if a slot's `restart_lsn` is behind the current WAL position by more than that limit. [PostgreSQL replication settings](https://www.postgresql.org/docs/18/runtime-config-replication.html#GUC-MAX-SLOT-WAL-KEEP-SIZE)

Use `idle_replication_slot_timeout` (PG 18+) to auto-invalidate idle slots. `wal_keep_size` is a simpler alternative to slots for WAL retention. Drop inactive slots immediately to prevent disk exhaustion.

Slot lag (MB behind): `SELECT slot_name, pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)/1024/1024 AS mb_behind FROM pg_replication_slots;`

Drop inactive slot: `SELECT pg_drop_replication_slot('slot_name');`

**Always confirm with a human before dropping replication slots.** Dropping an active or needed slot can cause downstream issues.

## Synchronous Commit Levels

| Level | Behavior | Use Case |
|-------|----------|----------|
| `off` | Returns immediately, no wait | Non-critical writes; risks losing ~600ms of commits on crash (no inconsistency) |
| `local` | Waits for local WAL fsync only | Local durability only; no standby wait |
| `remote_write` | Waits for standby OS buffer | Data loss on standby OS crash |
| `on` | Waits for standby WAL to disk when `synchronous_standby_names` is set; otherwise same as `local` | **Default. This level or higher recommended for HA** |
| `remote_apply` | Waits for standby to apply WAL | Strongest; read-your-writes |

Configure with `synchronous_standby_names`. Use `ANY N` for quorum or `FIRST N` for priority-based sync.

## Quorum and Failure

`FIRST 2 (s1, s2, s3)` is priority-based: waits for the 2 highest-priority connected standbys (s1+s2; s3 takes over only if one disconnects). `ANY 2 (s1, s2, s3)` is quorum-based: waits for any 2. With either, if only 1 is healthy, commits hang. Provision at least N+1 standbys: need 2 confirmations → provision 3. With a synchronous policy in effect, a backend commits locally first and then waits for the required standby confirmations, so a missing required standby delays the client response after the local commit. Cancelling the wait (query cancel or backend termination) ends it with a warning but does not roll back the local commit: the transaction stays committed on the primary and replication is unconfirmed. The client must reconcile an ambiguous outcome (check whether the write exists, or use an idempotency key) before retrying a non-idempotent write. `synchronous_commit` still controls how far each commit waits (see the levels above).

## Failover

`pg_ctl promote` or `SELECT pg_promote()` (SQL function, PG 12+) converts standby to primary. One-way: promoted standby cannot rejoin as standby without rebuild. `pg_rewind` can resync old primary to new primary — faster than full rebuild. It requires that the old primary (the target) has either `wal_log_hints=on` or data checksums enabled (`initdb --data-checksums`; checksums are the `initdb` default from PG 18), and also `full_page_writes=on` (the default). [PostgreSQL 17 pg_rewind](https://www.postgresql.org/docs/17/app-pgrewind.html) · [PostgreSQL 18 pg_rewind](https://www.postgresql.org/docs/18/app-pgrewind.html) If these prerequisites are not met (for example, `wal_log_hints` was off and the cluster has no checksums, or `full_page_writes` was off), `pg_rewind` cannot be used: rebuild the old primary from a fresh base backup with `pg_basebackup` taken from the new primary. After promotion: update connection strings, rebuild old primary as standby, reconfigure other standbys.

## Monitoring

On the primary, query `pg_stat_replication` for each connected standby's `state` (`streaming` = healthy, `catchup` = behind), `sync_state` (`sync`/`async`), and LSN positions (`sent_lsn`, `write_lsn`, `flush_lsn`, `replay_lsn`) to compute lag. On standbys, `pg_stat_wal_receiver` shows the receiver process status and `flushed_lsn`; compare `pg_last_wal_receive_lsn()` vs `pg_last_wal_replay_lsn()` for local replay lag.

Replication lag (MB): `SELECT application_name, pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn)/1024/1024 AS lag_mb FROM pg_stat_replication;`

Enable `wal_compression` (`pglz`, `lz4`, or `zstd`) to compress full page images in WAL (not all WAL data) — reduces WAL size for bandwidth-limited replication.
