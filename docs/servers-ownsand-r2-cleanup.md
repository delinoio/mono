# OwnSand R2 clean-up contract

## Scope

This contract covers R2 prefix deletion and upload expiry records in `servers/ownsand-api/`. The [control plane foundation](servers-ownsand-api-foundation.md#storage) describes snapshot export and URL signing.

## Runtime and Language

The worker runs in the Go control plane as part of the snapshot export implementation. It uses Postgres for job state and R2 for exported parts.

## Users and Operators

The control plane runs clean-up after organization and snapshot deletion and after failed exports. Operators use the job's logs to investigate retries.

## Interfaces and Contracts

[`DeleteOrganization`](servers-ownsand-api-foundation.md#device-removal-and-organization-deletion) records a job for `organizations/<organization_id>/` in the same transaction, after deleting the organization row. The cascade waits for every signing transaction that holds a snapshot row in the organization. The job's `final_sweep_after` is therefore at or after the expiry of every issued upload URL for the organization, including when the deleting process's clock is behind the signer. No signed URL can be issued for the organization after that commit because its snapshot records are gone.

The deletion records the job even if the organization never exported a snapshot. An empty prefix still requires a final sweep before the worker deletes the job. Each exported part is an independent object that the agent uploads with a presigned `PUT`, so there is no multipart upload to abort. The worker lists the organization prefix and deletes each object. Once all signed upload URLs for the organization have expired (15 minutes after the last one was issued), the worker sweeps the prefix again at or after the scheduled time. A successful final sweep deletes the job.

The worker retries failed R2 deletions until they succeed. An object counts as deleted only on a direct 200, 204 or 404 response to `DeleteObject`. The server follows no redirects for that request. A redirect response counts as a failed deletion. An invalid listing, including a truncated page without a continuation token, fails before any deletion and the worker retains the job for retry. The worker gives listing at most half the remaining sweep time to leave time for deletes. If the listing budget runs out, the worker can delete objects from the pages that it already validated. The next pass lists the prefix again. A sweep succeeds only after a complete listing and successful deletion of all its objects.

## Storage

- R2 clean-up jobs (`r2_cleanup_jobs`): a short transaction claims each due job for 10 minutes. The worker releases the connection and row lock before making R2 requests, which have a 9-minute deadline within the claim. A second transaction records the result if the claim still matches. A retry or final sweep is scheduled strictly after the job's previous due time. A reclaimed job uses the expired claim as its due time, so settlement cannot restore the older claim's timestamp. An interrupted job becomes due when its claim expires. If the listing or sweep budget runs out after a confirmed deletion, the worker retries the prefix on the next pass and preserves the failure count. Exhausting a budget without progress or timing out on an individual request uses exponential backoff, capped at one hour.
- Upload expiry record (`snapshot_upload_expiries`, recorded): migration `0038_snapshot_upload_expiries.sql` adds one row per snapshot with the latest expiry of the upload URLs that the signer issued for it. The signing transaction upserts it with the later of the stored and the new expiry while it holds the snapshot row `FOR SHARE`. Every clean-up job (organization deletion, snapshot deletion, a failed export attempt and a failed verification) sets `final_sweep_after` to the later of 15 minutes after the job is recorded and the latest recorded expiry of its snapshot, or of every snapshot of the organization for the organization prefix. The table has no foreign key, so a record outlives its snapshot until the clean-up worker deletes the records whose expiry ended more than 24 hours ago at the start of each pass. An older server that does not write the table keeps its previous final sweep time.

## Security

The [control plane security contract](servers-ownsand-api-foundation.md#security) governs credentials and signing. A sweep is scoped to the prefix recorded by the control plane.

## Logging

The worker logs failed R2 sweeps as `r2_cleanup_failed` and database job failures as `r2_cleanup_job_failed`. It logs `r2_cleanup_completed` after the transaction that deletes the job commits. The [control plane logging contract](servers-ownsand-api-foundation.md#logging) governs sensitive fields.

## Build and Test

Run the `internal/api` and `internal/objectstore` Go tests for `servers/ownsand-api`. The API tests use the [Postgres fixture](servers-ownsand-api-foundation.md#build-and-test) and the R2 tests use a fixture store.

## Dependencies and Integrations

The worker depends on the snapshot signing flow and the object store configured by the [control plane](servers-ownsand-api-foundation.md#configuration).

## Change Triggers

Update this contract when job claims, retries, final sweep timing, or upload expiry retention changes. Update the [control plane foundation](servers-ownsand-api-foundation.md) when the organization deletion or snapshot export flows change.

## References

- [OwnSand project](project-ownsand.md)
- [Repository defaults](repository-defaults.md)
