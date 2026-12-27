// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::{Duration, Utc};
use prost::Message;
use sandflow_worker::{Definition, Execution, Mode, Run, Status, Time};
use sqlx::{PgPool, Postgres, Transaction};
use uuid::Uuid;

use crate::{Result, flow};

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

pub async fn trigger(pool: &PgPool) -> Result<bool> {
    let mut tx = pool.begin().await?;
    let row: Option<(Uuid, Vec<u8>, Time)> = sqlx::query_as(
        "SELECT workflow_id,definition,now() FROM workflows WHERE next_trigger<=now()
        ORDER BY next_trigger LIMIT 1 FOR UPDATE SKIP LOCKED",
    )
    .fetch_optional(&mut *tx)
    .await?;
    let Some((id, raw, now)) = row else {
        return Ok(false);
    };
    let w = flow::Workflow::decode(raw.as_slice())?;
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
    sqlx::query("INSERT INTO runs(run_id,workflow_id,state,summary,due_at) VALUES($1,$2,$3,$4,$5)")
        .bind(Uuid::parse_str(&e.run.id)?)
        .bind(id)
        .bind(serde_json::to_vec(&e)?)
        .bind(summary(&e))
        .bind(now)
        .execute(&mut *tx)
        .await?;
    let next = (w.interval_seconds > 0).then(|| now + Duration::seconds(w.interval_seconds.into()));
    sqlx::query("UPDATE workflows SET next_trigger=$2 WHERE workflow_id=$1")
        .bind(id)
        .bind(next)
        .execute(&mut *tx)
        .await?;
    tx.commit().await?;
    Ok(true)
}

pub struct Claim {
    pub execution: Execution,
    pub owner: String,
    lease: Uuid,
    id: Uuid,
    workflow: Uuid,
}

pub async fn claim(pool: &PgPool) -> Result<Option<Claim>> {
    let lease = Uuid::now_v7();
    let row: Option<(Uuid, Uuid, String, Vec<u8>)> = sqlx::query_as(
        "WITH candidate AS (
        SELECT run_id FROM runs WHERE due_at<=now() AND (lease_until IS NULL OR lease_until<=now())
        ORDER BY due_at,run_id LIMIT 1 FOR UPDATE SKIP LOCKED)
        UPDATE runs r SET lease_id=$1,lease_until=now()+interval '1 minute'
        FROM candidate c,workflows w WHERE c.run_id=r.run_id AND w.workflow_id=r.workflow_id
        RETURNING r.run_id,r.workflow_id,w.owner_id,r.state",
    )
    .bind(lease)
    .fetch_optional(pool)
    .await?;
    let Some((id, workflow, owner, raw)) = row else {
        return Ok(None);
    };
    let execution: Execution = serde_json::from_slice(&raw)?;
    if id.to_string() != execution.run.id || workflow.to_string() != execution.run.workflow_id {
        return Err("invalid run identity".into());
    }
    Ok(Some(Claim {
        execution,
        owner,
        lease,
        id,
        workflow,
    }))
}

impl Claim {
    pub async fn commit(self, pool: &PgPool) -> Result<()> {
        let e = self.execution;
        let r = &e.run;
        let due = match r.status {
            Status::Running => Some(Utc::now()),
            Status::Waiting => r.wake_at,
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
            "UPDATE runs SET state=$2,summary=$3,due_at=$4,lease_id=NULL,lease_until=NULL WHERE \
             run_id=$1",
        )
        .bind(self.id)
        .bind(raw)
        .bind(summary(&e))
        .bind(due)
        .execute(&mut *tx)
        .await?;
        tx.commit().await?;
        tracing::info!(run_id=r.id,status=?r.status,"sandflow_run_advanced");
        Ok(())
    }
}
