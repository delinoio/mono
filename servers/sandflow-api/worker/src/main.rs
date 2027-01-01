// SPDX-License-Identifier: FSL-1.1-ALv2

mod agent;
mod ownsand;

#[allow(dead_code, clippy::all)]
mod own {
    include!(concat!(env!("OUT_DIR"), "/delino.ownsand.v1.rs"));
}
mod rpc;
mod sandbox;
mod store;

#[allow(dead_code, clippy::all)]
mod accounts {
    include!(concat!(env!("OUT_DIR"), "/delino.accounts.v1.rs"));
}

#[allow(dead_code, clippy::all)]
mod crew {
    include!(concat!(env!("OUT_DIR"), "/delino.sandcrew.v1.rs"));
}
#[allow(dead_code, clippy::all)]
mod sand {
    include!(concat!(env!("OUT_DIR"), "/delino.sandrun.v1.rs"));
}
#[allow(dead_code, clippy::all)]
mod flow {
    include!(concat!(env!("OUT_DIR"), "/delino.sandflow.v1.rs"));
}

use std::{sync::Arc, time::Duration};

use chrono::Utc;
use futures_util::future::join_all;
use sandflow_worker::Kind;
use sqlx::{PgPool, postgres::PgPoolOptions};
use tokio::{
    task::JoinSet,
    time::{Instant, sleep, timeout_at},
};

type Result<T> = std::result::Result<T, Box<dyn std::error::Error + Send + Sync>>;

fn setting(value: Option<String>, fallback: &str) -> String {
    value
        .as_deref()
        .map(str::trim)
        .filter(|v| !v.is_empty())
        .unwrap_or(fallback)
        .to_owned()
}

async fn advance(pool: &PgPool, clients: &rpc::Clients, turn_deadline: Instant) -> Result<bool> {
    let Some(mut claim) = store::claim(pool).await? else {
        return Ok(false);
    };
    if clients
        .authorize(
            &claim.owner,
            &claim.execution.organization_id,
            claim.membership,
            turn_deadline,
        )
        .await
        .is_err()
    {
        claim.defer(pool).await?;
        return Ok(true);
    }
    let due = claim.execution.run.prepare(Utc::now())?;
    let owner = &claim.owner;
    let e = &claim.execution;
    // Leave time to persist ambiguous RPC outcomes before the worker drops
    // the turn. Cancelling a dev-session creation at the turn deadline would
    // otherwise leave the original attempt eligible for another creation.
    let deadline =
        (Instant::now() + Duration::from_secs(40)).min(turn_deadline - Duration::from_secs(5));
    let responses = join_all(due.into_iter().map(|i| async move {
        let step = &e.run.steps[i];
        let response = async {
            if owner.trim().is_empty()
                || owner.trim() != owner
                || owner.contains([',', '\r', '\n'])
                || !e.runner_profile_id.is_empty()
                    && !uuid::Uuid::parse_str(&e.runner_profile_id)
                        .is_ok_and(|v| v.get_version_num() == 7)
                || [&e.organization_id, &step.latest().id]
                    .iter()
                    .any(|id| !uuid::Uuid::parse_str(id).is_ok_and(|v| v.get_version_num() == 7))
            {
                return Err("Invalid workflow identity or runner profile.".into());
            }
            match step.kind {
                Kind::Manager | Kind::Agent | Kind::CrewSend => {
                    agent::execute(&clients.crew, owner, e, step, deadline).await
                }
                Kind::Script | Kind::Command if !e.runner_profile_id.is_empty() => {
                    sandbox::execute(&clients.run, owner, e, step, deadline).await
                }
                _ => ownsand::execute(&clients.own, owner, e, step, deadline).await,
            }
        }
        .await
        .unwrap_or_else(|error| error.response(step.latest()));
        (i, response, Utc::now())
    }))
    .await;
    let mut completed = 0_i64;
    for (index, response, ended) in responses {
        claim.execution.run.consume(index, response, ended);
        let step = &claim.execution.run.steps[index];
        if step.kind.billable() && step.status == sandflow_worker::Status::Succeeded {
            completed += 1;
        }
    }
    claim.execution.run.schedule(Utc::now());
    claim.commit(pool, completed).await?;
    Ok(true)
}

async fn worker(pool: PgPool, clients: Arc<rpc::Clients>, scheduler: bool) {
    loop {
        let deadline = Instant::now() + Duration::from_secs(50);
        let turn = async {
            if scheduler {
                store::trigger(&pool, &clients, deadline).await
            } else {
                advance(&pool, &clients, deadline).await
            }
        };
        match timeout_at(deadline, turn).await {
            Ok(Ok(true)) => continue,
            Ok(Ok(false)) => {}
            _ => tracing::warn!(scheduler, "sandflow_worker_failed"),
        }
        sleep(Duration::from_secs(1)).await;
    }
}

async fn run() -> Result<()> {
    let _ = sandflow_worker::rustls_provider::install_default();
    let clients = Arc::new(rpc::Clients::new()?);
    let pool = PgPoolOptions::new()
        .max_connections(6)
        .connect(&setting(std::env::var("DATABASE_URL").ok(), ""))
        .await?;
    let mut workers = JoinSet::new();
    workers.spawn(worker(pool.clone(), clients.clone(), true));
    for _ in 0..4 {
        workers.spawn(worker(pool.clone(), clients.clone(), false));
    }
    tracing::info!("sandflow_worker_started");
    tokio::select! {
        _=workers.join_next()=>Err("worker stopped".into()),
        _=tokio::signal::ctrl_c()=>Ok(()),
    }
}

#[tokio::main]
async fn main() -> std::process::ExitCode {
    tracing_subscriber::fmt()
        .json()
        .with_env_filter("sandflow_worker=info")
        .with_target(false)
        .init();
    if run().await.is_err() {
        tracing::error!("sandflow_worker_stopped");
        return std::process::ExitCode::FAILURE;
    }
    std::process::ExitCode::SUCCESS
}
