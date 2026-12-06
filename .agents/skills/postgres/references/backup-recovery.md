---
title: Backup and Recovery
description: Logical/physical backups, PITR, WAL archiving, backup tools, and recovery strategies
tags: postgres, backup, recovery, pitr, pg_dump, pg_basebackup, wal-archiving, operations
---

# Backup and Recovery

**FUNDAMENTAL RULE: Backups are useless until you've successfully tested recovery.**

## Logical Backups (pg_dump)
Exports as SQL or custom format; portable across PG versions and architectures. Formats: `-Fp` (plain SQL), `-Fc` (custom compressed, selective restore), `-Fd` (directory, parallel with `-j`), `-Ft` (tar, avoid). Use `-Fd -j 4` for large DBs. Restore depends on the format: `-Fp` (plain SQL) is restored with `psql`, for example `psql -X -v ON_ERROR_STOP=1 -d dbname -f dump.sql` into a prepared target database; `-Fc`, `-Fd` and `-Ft` archives are restored with `pg_restore`, for example `pg_restore -d dbname file.dump` for a custom archive (directory and tar archives also use `pg_restore`). `pg_restore` options apply to archive formats only: `-j` for parallel restore and `-t tablename` for selective table restore do not work with a plain SQL dump. Slow for large DBs; RPO = backup frequency (typically 24h).

## Physical Backups (pg_basebackup)
A full `pg_basebackup` copies the entire database cluster and can be faster for large clusters. For a physical restore, use the same PostgreSQL major version as the source and a compatible platform with the same hardware architecture. [PostgreSQL standby planning](https://www.postgresql.org/docs/18/warm-standby.html#STANDBY-PLANNING)

For a move between hardware architectures, such as x86_64 to ARM64, use the [logical backup and restore procedure](#logical-backups-pg_dump). [PostgreSQL SQL dump documentation](https://www.postgresql.org/docs/18/backup-dump.html)

Prefer `pg_basebackup` for physical backups. Use `-Ft -z -P` for compressed tar with progress.

For a manual backup on PostgreSQL 15 or later, start the backup with a label that identifies it.

```sql
SELECT pg_backup_start('my-base-backup');
```

Copy PGDATA **and the data of every external tablespace**. Archive symbolic links as links. Keep the same database session open through the file copy, then run this command in that session.

```sql
SELECT * FROM pg_backup_stop();
```

The command returns one row with three fields. Write the second field byte for byte to `backup_label` in the backup root. If the third field is nonempty, write it byte for byte to `tablespace_map` in the backup root. Make sure the archive contains every WAL segment from the backup start through the backup stop. [PostgreSQL low-level base backup procedure](https://www.postgresql.org/docs/current/continuous-archiving.html#BACKUP-LOWLEVEL-BASE-BACKUP)

On PostgreSQL 14 or earlier, use `pg_basebackup` or follow the nonexclusive backup procedure in the manual for your server version where available. [PostgreSQL 14 nonexclusive low-level base backup procedure](https://www.postgresql.org/docs/14/continuous-archiving.html#BACKUP-LOWLEVEL-BASE-BACKUP-NONEXCLUSIVE)

### Final WAL segment of a manual backup on a primary or a standby

The first field of the `pg_backup_stop()` row names the last WAL segment that the backup requires. The backup is not complete until that segment is in the WAL archive. How the final segment reaches the archive depends on where you run the backup. [PostgreSQL low-level base backup procedure](https://www.postgresql.org/docs/18/continuous-archiving.html#BACKUP-LOWLEVEL-BASE-BACKUP)

- **On a primary:** `pg_backup_stop()` switches to the next WAL segment on its own, so the last required segment becomes ready to archive. When `archive_mode` is enabled and the `wait_for_archive` parameter is `true` (the default), the call returns only after that segment is archived. With `wait_for_archive => false`, the call returns as soon as the stop record is written to WAL, so your backup process must confirm the archive itself. An interrupted wait, for example from a `statement_timeout`, can leave the backup invalid.
- **On a standby:** `pg_backup_stop()` cannot switch WAL segments. Run `pg_switch_wal()` on the primary to complete the last required segment, so that the primary can archive it. The call waits for archiving only when the standby has `archive_mode = always`. With any other `archive_mode`, it returns without waiting, and nothing on the standby confirms that the last required segment is archived.

In every case, check that the segment that `pg_backup_stop()` names, and every segment since the backup start, is present in the archive before you treat the backup as complete. Use `pg_stat_archiver` on the server that archives the WAL and list the archive itself. If archiving is delayed or failing, the backup stays incomplete and cannot be restored.

### Verify a physical backup

On PostgreSQL 13–17, `pg_verifybackup` checks tar backups after extraction to a plain layout. On PostgreSQL 18, you can check the compressed archives directly against `backup_manifest`. Run the PostgreSQL 18 verifier on the directory containing the manifest and all the tar files. This command skips verification of the WAL required for recovery. [PostgreSQL 17 verifier](https://www.postgresql.org/docs/17/app-pgverifybackup.html) · [PostgreSQL 18 verifier](https://www.postgresql.org/docs/18/app-pgverifybackup.html)

```sh
pg_verifybackup --format=tar --no-parse-wal /path/to/tar-backup
```

For a PostgreSQL 13–17 tar backup, or to verify WAL from a PostgreSQL 18 tar backup, start with a separate, empty staging directory. [PostgreSQL base backup formats](https://www.postgresql.org/docs/18/app-pgbasebackup.html)

Identify each archive by the suffix that the backup used. `pg_basebackup` names the archives `base.tar`, `<OID>.tar` for each external tablespace and `pg_wal.tar`, and `--compress` adds `.gz`, `.lz4` or `.zst` to the names. Server-side compression of streamed WAL is not applied, so `pg_wal.tar` is compressed only with client-side gzip and is otherwise a plain `.tar` file. Extract each archive with a tool that matches its suffix: `tar --auto-compress -xf <archive>` where your `tar` supports the suffix, or pipe the output of `lz4 -dc` or `zstd -dc` into `tar -xf -`. Use plain `tar -xf` for `.tar`. [pg_basebackup tar format](https://www.postgresql.org/docs/18/app-pgbasebackup.html)

1. Extract `base.tar` (or `base.tar.gz`, `base.tar.lz4`, `base.tar.zst`) into the staging directory and copy `backup_manifest` into its root.
2. For each external tablespace, extract its `<OID>.tar` archive, with the compression suffix of the backup if any, into `pg_tblspc/<OID>` under the staging directory. [Backup manifest file paths](https://www.postgresql.org/docs/18/backup-manifest-files.html)
3. If the backup has a separate `pg_wal.tar` archive (or `pg_wal.tar.gz`), extract it into `pg_wal` under the staging directory. If WAL is in the base archive, it is already under `pg_wal` after extraction. If the backup lacks any WAL segments required by the manifest, retrieve them from the WAL archive and put the uncompressed segment files in `pg_wal`. [Backup manifest WAL ranges](https://www.postgresql.org/docs/18/backup-manifest-wal-ranges.html)

For an existing plain backup, check that `backup_manifest` is in the root, each `pg_tblspc/<OID>` entry leads to the backed-up tablespace files, and `pg_wal` contains the required segments. Run the verifier from the same PostgreSQL major version as the backup on the plain or staged directory. With WAL parsing enabled by default, this checks the backup against the manifest and parses the WAL required for recovery. [PostgreSQL 18 verifier](https://www.postgresql.org/docs/18/app-pgverifybackup.html)

```sh
pg_verifybackup /path/to/plain-backup
```

## PITR (Point-in-Time Recovery)
Requires base backup + continuous WAL archiving. Restores to any timestamp, transaction, or named restore point. Without PITR: restore only to backup time (potentially lose hours). For archive-based PITR, assess the recovery point objective (RPO) using the measured delay from transaction commit to durable storage of the WAL needed to recover that commit. `archive_command` must return 0 ONLY when file is safely stored—premature 0 = data loss risk. `wal_level` must be `replica` or `logical` (not `minimal`).

PostgreSQL archives only completed WAL segments. With the default `archive_timeout = 0`, a low-write primary can leave committed transactions in an unfinished segment for a long time. If the primary loses its local WAL, recovery from the archive can only reach the latest point covered by a continuous sequence of durably archived WAL. [PostgreSQL WAL configuration](https://www.postgresql.org/docs/current/runtime-config-wal.html#GUC-ARCHIVE-TIMEOUT)

A positive `archive_timeout` can force a switch after the configured interval if there has been database activity. When there has been WAL activity since the last switch, `pg_switch_wal()` can complete the current segment immediately. A switch makes the completed segment eligible for archiving. Monitor `pg_stat_archiver` for failures and verify when the required WAL reaches durable archive storage. If delivery fails, the archive recovery point stays at the last point covered by durable WAL. [PostgreSQL WAL configuration](https://www.postgresql.org/docs/current/runtime-config-wal.html#GUC-ARCHIVE-TIMEOUT) · [PostgreSQL backup control functions](https://www.postgresql.org/docs/current/functions-admin.html#FUNCTIONS-ADMIN-BACKUP)

## WAL Archiving
`archive_mode=on` plus an `archive_command` (or `archive_library`) that honors this contract. Prefer a dedicated archiver (pgBackRest, WAL-G or Barman) over a hand-written one-liner. **Do not use `test ! -f /archive/%f && cp %p /archive/%f`**: `cp` returning does not mean the data is durable, and the existence check treats every retry as a failure, even when an earlier attempt copied identical bytes, so archiving can stall on a file that is already stored. A custom archive script must follow these steps.

- **Prepare the file.** Copy `%p` to a unique temporary file in the archive directory and fsync the temporary file.
- **Publish the file.** Use an atomic operation that fails if the final name exists, such as Linux `renameat2` with `RENAME_NOREPLACE`. Use it even if an earlier check found the final name absent. If publication succeeds, fsync the archive directory before exiting 0.
- **Handle an existing file.** If the final name already exists, including when publication returns `EEXIST`, compare the published bytes with `%p` (for example, with `cmp`). If the bytes differ, exit nonzero and leave the published file untouched. If they match, fsync the published file and the archive directory before exiting 0.
- **Handle other errors.** Exit nonzero on any other publication error or on a copy, comparison, or fsync error. If the filesystem does not support atomic publication without replacement, exit nonzero. Clean up only this attempt's unused temporary file and leave the published file in place.

**Test the archive command as the postgres OS user** (not root) since permission issues are common. Monitor `pg_stat_archiver` for `failed_count`, `last_archived_time`. Archive failures prevent WAL recycling → disk fills.

## Tool Comparison
| Tool | Use case |
|------|----------|
| pg_dump | Small DBs, migrations, selective restore |
| pg_basebackup | Basic PITR, built-in |
| pgBackRest | Production—parallel, incremental, S3/GCS/Azure, retention |
| Barman | Enterprise PITR, retention policies |
| WAL-G | Cloud-native, S3/GCS/Azure |

## RPO/RTO
- Logical only: RPO = backup interval (hours). RTO = hours.
- Archive-based PITR: Assess RPO from the measured commit-to-durable-archive delay, including the wait for WAL segment completion and any delay in archive delivery. RTO = hours.
- Synchronous replication: RPO = 0 only for acknowledged commits whose `synchronous_commit` mode waited for durable standby WAL (`on` or `remote_apply`, with `synchronous_standby_names` configured and a synchronous standby connected), and only when you fail over to a standby that has received that WAL. Commits made with `local`, `remote_write` or `off` can be lost on failover: `local` and `off` do not wait for a standby, and `remote_write` waits only until the standby has written the WAL to the operating system, not flushed it to disk. RTO = seconds to minutes (failover).

## Operational Rules
- [Verify physical backup integrity](#verify-a-physical-backup) with `pg_verifybackup` (PG 13+)
- Test recovery / PITR regularly
- Take backups from standby to avoid impacting primary
- Retention: 7 daily, 4 weekly, 12 monthly
- Monitor archive growth and backup age
- **Never assume backups work without testing**
