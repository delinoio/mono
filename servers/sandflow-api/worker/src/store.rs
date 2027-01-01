// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::{Duration, Utc};
use prost::Message;
use sandflow_worker::{Definition, Execution, Mode, Run, Status, Time};
use sqlx::{PgPool, Postgres, Transaction};
use tokio::time::Instant;
use uuid::Uuid;

use crate::{Result, Stage, Turn, flow, rpc};

fn timestamp(t: Time) -> prost_types::Timestamp {
    prost_types::Timestamp {
        seconds: t.timestamp(),
        nanos: t.timestamp_subsec_nanos() as i32,
    }
}

fn summary(e: &Execution) -> Vec<u8> {
    let r = &e.run;
    flow::Run {
        run_id: r.id.clone(),
        workflow_id: r.workflow_id.clone(),
        organization_id: e.organization_id.clone(),
        status: match r.status {
            Status::Running => flow::Status::Running,
            Status::Waiting => flow::Status::Waiting,
            Status::Succeeded => flow::Status::Succeeded,
            Status::Paused => flow::Status::Paused,
            Status::Cancelled => flow::Status::Cancelled,
        } as i32,
        error: r.error.clone(),
        created_at: Some(timestamp(r.created_at)),
        updated_at: Some(timestamp(r.updated_at)),
        wake_at: r.wake_at.map(timestamp),
        ..Default::default()
    }
    .encode_to_vec()
}

async fn memory(tx: &mut Transaction<'_, Postgres>, id: Uuid) -> Result<(i64, String)> {
    Ok(sqlx::query_as(
        "SELECT revision,markdown FROM memory WHERE workflow_id=$1 ORDER BY revision DESC LIMIT 1",
    )
    .bind(id)
    .fetch_optional(&mut **tx)
    .await?
    .unwrap_or_default())
}

pub async fn trigger(
    pool: &PgPool,
    clients: &rpc::Clients,
    turn_deadline: Instant,
    turn: &mut Turn,
) -> Result<bool> {
    type Timer = (Uuid, Vec<u8>, Time, String, Uuid);
    turn.stage = Stage::Select;
    let row: Option<Timer> = sqlx::query_as(
        "SELECT workflow_id,definition,next_trigger,owner_id,membership_id FROM workflows WHERE \
         next_trigger<=now()
        AND membership_id IS NOT NULL ORDER BY next_trigger LIMIT 1",
    )
    .fetch_optional(pool)
    .await?;
    let Some((id, raw, due, owner, member)) = row else {
        return Ok(false);
    };
    turn.workflow_id = Some(id.to_string());
    turn.stage = Stage::Decode;
    let w = match flow::Workflow::decode(raw.as_slice()) {
        Ok(w) => w,
        Err(_) => {
            turn.stage = Stage::Commit;
            sqlx::query(
                "UPDATE workflows SET next_trigger=now()+interval '1 minute' WHERE workflow_id=$1 \
                 AND next_trigger=$2 AND definition=$3",
            )
            .bind(id)
            .bind(due)
            .bind(&raw)
            .execute(pool)
            .await?;
            tracing::warn!(workflow_id=%id,"sandflow_workflow_undecodable");
            return Ok(true);
        }
    };
    turn.stage = Stage::Authorize;
    if let Err(error) = clients
        .authorize(&owner, &w.organization_id, member, turn_deadline)
        .await
    {
        if Instant::now() >= turn_deadline {
            turn.stage = Stage::Timeout;
            return Err(error.into());
        }
        turn.stage = Stage::Commit;
        let deferred = sqlx::query(
            "UPDATE workflows SET next_trigger=now()+interval '1 minute' WHERE workflow_id=$1 AND \
             next_trigger=$2 AND definition=$3 AND owner_id=$4 AND membership_id=$5",
        )
        .bind(id)
        .bind(due)
        .bind(&raw)
        .bind(&owner)
        .bind(member)
        .execute(pool)
        .await?;
        if deferred.rows_affected() == 1 {
            tracing::warn!(workflow_id=%id, scheduler=true, "sandflow_access_deferred");
        }
        turn.stage = Stage::Authorize;
        turn.failed = true;
        return Ok(true);
    }
    turn.stage = Stage::Prepare;
    let mut tx = pool.begin().await?;
    let now: Option<Time> = sqlx::query_scalar(
        "SELECT now() FROM workflows WHERE workflow_id=$1 AND next_trigger=$2 AND definition=$3 \
         AND owner_id=$4 AND membership_id = $5 FOR UPDATE SKIP LOCKED",
    )
    .bind(id)
    .bind(due)
    .bind(&raw)
    .bind(owner)
    .bind(member)
    .fetch_optional(&mut *tx)
    .await?;
    let Some(now) = now else { return Ok(false) };
    let next = (w.interval_seconds > 0).then(|| now + Duration::seconds(w.interval_seconds.into()));
    // Check after acquiring the lock shared with StartRun, so the query sees
    // any run that a caller inserted before releasing the lock.
    let skipped = sqlx::query(
        "UPDATE workflows SET next_trigger=$2,last_skipped_at=$3,skipped_count=skipped_count+1
         WHERE workflow_id=$1 AND EXISTS (
             SELECT 1 FROM runs WHERE workflow_id=$1 AND finished_at IS NULL
         )",
    )
    .bind(id)
    .bind(next)
    .bind(now)
    .execute(&mut *tx)
    .await?;
    if skipped.rows_affected() == 1 {
        turn.stage = Stage::Commit;
        tx.commit().await?;
        tracing::info!(workflow_id=%id, "sandflow_schedule_skipped");
        return Ok(true);
    }
    let (rev, markdown) = memory(&mut tx, id).await?;
    let mode = match w.mode() {
        flow::Mode::Goal => Mode::Goal,
        flow::Mode::Typescript => Mode::Typescript,
        _ => return Err("invalid workflow mode".into()),
    };
    let definition = Definition {
        mode,
        source: w.source,
        constraints: w.constraints,
        allow_delegation: w.allow_delegation,
    };
    let e = Execution {
        run: Run::new(id.to_string(), definition, markdown, now),
        organization_id: w.organization_id,
        runner_profile_id: w.runner_profile_id,
        vendor: w.vendor,
        memory_revision: rev.try_into()?,
    };
    turn.stage = Stage::Commit;
    sqlx::query("INSERT INTO runs(run_id,workflow_id,state,summary,due_at) VALUES($1,$2,$3,$4,$5)")
        .bind(Uuid::parse_str(&e.run.id)?)
        .bind(id)
        .bind(serde_json::to_vec(&e)?)
        .bind(summary(&e))
        .bind(now)
        .execute(&mut *tx)
        .await?;
    sqlx::query("UPDATE workflows SET next_trigger=$2 WHERE workflow_id=$1")
        .bind(id)
        .bind(next)
        .execute(&mut *tx)
        .await?;
    tx.commit().await?;
    Ok(true)
}

pub struct Claim {
    pub membership: Uuid,
    pub execution: Execution,
    pub owner: String,
    lease: Uuid,
    id: Uuid,
    workflow: Uuid,
}

pub async fn claim(pool: &PgPool, turn: &mut Turn) -> Result<Option<Claim>> {
    turn.stage = Stage::Select;
    let lease = Uuid::now_v7();
    type PendingRun = (Uuid, Uuid, String, Vec<u8>, Uuid);
    let row: Option<PendingRun> = sqlx::query_as(
        "WITH candidate AS (
        SELECT run_id FROM runs JOIN workflows USING(workflow_id) WHERE due_at<=now() AND \
         (lease_until IS NULL OR lease_until<=now())
        AND membership_id IS NOT NULL ORDER BY due_at,run_id LIMIT 1 FOR UPDATE OF runs SKIP \
         LOCKED)
        UPDATE runs r SET lease_id=$1,lease_until=now()+interval '1 minute'
        FROM candidate c,workflows w WHERE c.run_id=r.run_id AND w.workflow_id=r.workflow_id
        RETURNING r.run_id,r.workflow_id,w.owner_id,r.state,w.membership_id",
    )
    .bind(lease)
    .fetch_optional(pool)
    .await?;
    let Some((id, workflow, owner, raw, membership)) = row else {
        return Ok(None);
    };
    turn.run_id = Some(id.to_string());
    turn.stage = Stage::Decode;
    let execution: Execution = serde_json::from_slice(&raw)?;
    if id.to_string() != execution.run.id || workflow.to_string() != execution.run.workflow_id {
        return Err("invalid run identity".into());
    }
    Ok(Some(Claim {
        membership,
        execution,
        owner,
        lease,
        id,
        workflow,
    }))
}

impl Claim {
    pub async fn defer(self, pool: &PgPool) -> Result<()> {
        let deferred = sqlx::query(
            "UPDATE runs SET due_at=now()+interval '1 minute',lease_id=NULL,lease_until=NULL \
             WHERE run_id=$1 AND lease_id=$2 AND lease_until>clock_timestamp()",
        )
        .bind(self.id)
        .bind(self.lease)
        .execute(pool)
        .await?;
        if deferred.rows_affected() == 1 {
            tracing::warn!(run_id=%self.id, scheduler=false, "sandflow_access_deferred");
        }
        Ok(())
    }

    pub async fn commit(self, pool: &PgPool, completed: i64) -> Result<()> {
        let e = self.execution;
        let r = &e.run;
        let due = match r.status {
            Status::Running => Some(Utc::now()),
            Status::Waiting => r.wake_at,
            _ => None,
        };
        let finished_at = match r.status {
            Status::Succeeded | Status::Cancelled => Some(r.updated_at),
            _ => None,
        };
        let raw = serde_json::to_vec(&e)?;
        let mut tx = pool.begin().await?;
        let valid: Option<bool> = sqlx::query_scalar(
            "SELECT lease_until>clock_timestamp() FROM runs WHERE run_id=$1 AND lease_id=$2 FOR \
             UPDATE",
        )
        .bind(self.id)
        .bind(self.lease)
        .fetch_optional(&mut *tx)
        .await?;
        if valid != Some(true) {
            return Err("lease lost".into());
        }
        if completed > 0 {
            // Only this lease can commit the transition to succeeded.
            let added = sqlx::query(
                "INSERT INTO product_usage \
                 (organization_id,meter,window_start,quantity,amount_usd_micros)
             VALUES ($1,$2,date_bin('5 minutes',clock_timestamp(),'epoch'),$3,$4)
             ON CONFLICT(organization_id,meter,window_start) DO UPDATE
             SET quantity=product_usage.quantity+excluded.quantity,
             amount_usd_micros=product_usage.amount_usd_micros+excluded.amount_usd_micros
             WHERE product_usage.attempts=0",
            )
            .bind(Uuid::parse_str(&e.organization_id)?)
            .bind(crate::accounts::Meter::SandflowStep as i32)
            .bind(completed)
            .bind(completed * 1000)
            .execute(&mut *tx)
            .await?;
            if added.rows_affected() != 1 {
                return Err("step usage window sealed".into());
            }
        }
        if r.status == Status::Succeeded && !r.memory.is_empty() {
            sqlx::query("SELECT workflow_id FROM workflows WHERE workflow_id=$1 FOR UPDATE")
                .bind(self.workflow)
                .fetch_one(&mut *tx)
                .await?;
            let (rev, markdown) = memory(&mut tx, self.workflow).await?;
            if rev == i64::from(e.memory_revision) && markdown != r.memory {
                sqlx::query("INSERT INTO memory(workflow_id,revision,markdown) VALUES($1,$2,$3)")
                    .bind(self.workflow)
                    .bind(rev + 1)
                    .bind(&r.memory)
                    .execute(&mut *tx)
                    .await?;
            }
        }
        sqlx::query(
            "UPDATE runs SET \
             state=$2,summary=$3,due_at=$4,finished_at=$5,lease_id=NULL,lease_until=NULL WHERE \
             run_id=$1",
        )
        .bind(self.id)
        .bind(raw)
        .bind(summary(&e))
        .bind(due)
        .bind(finished_at)
        .execute(&mut *tx)
        .await?;
        tx.commit().await?;
        tracing::info!(run_id=r.id,status=?r.status,"sandflow_run_advanced");
        Ok(())
    }
}
