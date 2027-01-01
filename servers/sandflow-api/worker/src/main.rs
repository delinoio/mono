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

#[derive(Clone, Copy, Default)]
enum Stage {
    #[default]
    Select,
    Decode,
    Authorize,
    Prepare,
    Commit,
    Timeout,
}

impl Stage {
    fn as_str(self) -> &'static str {
        match self {
            Self::Select => "select",
            Self::Decode => "decode",
            Self::Authorize => "authorize",
            Self::Prepare => "prepare",
            Self::Commit => "commit",
            Self::Timeout => "timeout",
        }
    }
}

// Tracks which operation the current turn is performing and the selected row
// so a failure record still identifies the row and stage after a timeout.
#[derive(Default)]
struct Turn {
    stage: Stage,
    run_id: Option<String>,
    workflow_id: Option<String>,
    failed: bool,
}

enum Ended {
    Returned(Result<bool>),
    Elapsed,
}

fn log_failure(scheduler: bool, turn: &Turn) {
    let stage = turn.stage.as_str();
    match (turn.run_id.as_deref(), turn.workflow_id.as_deref()) {
        (Some(run_id), Some(workflow_id)) => {
            tracing::warn!(
                scheduler,
                stage,
                run_id,
                workflow_id,
                "sandflow_worker_failed"
            )
        }
        (Some(run_id), None) => tracing::warn!(scheduler, stage, run_id, "sandflow_worker_failed"),
        (None, Some(workflow_id)) => {
            tracing::warn!(scheduler, stage, workflow_id, "sandflow_worker_failed")
        }
        (None, None) => tracing::warn!(scheduler, stage, "sandflow_worker_failed"),
    }
}

fn finish(scheduler: bool, turn: &mut Turn, end: Ended) -> bool {
    match end {
        Ended::Returned(Ok(true)) => {
            if turn.failed {
                log_failure(scheduler, turn);
            }
            return true;
        }
        Ended::Returned(Ok(false)) => {}
        Ended::Returned(Err(_)) => log_failure(scheduler, turn),
        Ended::Elapsed => {
            turn.stage = Stage::Timeout;
            log_failure(scheduler, turn);
        }
    }
    false
}

async fn advance(
    pool: &PgPool,
    clients: &rpc::Clients,
    turn_deadline: Instant,
    turn: &mut Turn,
) -> Result<bool> {
    let Some(mut claim) = store::claim(pool, turn).await? else {
        return Ok(false);
    };
    turn.stage = Stage::Authorize;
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
        turn.stage = Stage::Commit;
        claim.defer(pool).await?;
        turn.stage = Stage::Authorize;
        turn.failed = true;
        return Ok(true);
    }
    turn.stage = Stage::Prepare;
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
    turn.stage = Stage::Commit;
    claim.commit(pool, completed).await?;
    Ok(true)
}

async fn worker(pool: PgPool, clients: Arc<rpc::Clients>, scheduler: bool) {
    loop {
        let deadline = Instant::now() + Duration::from_secs(50);
        let mut turn = Turn::default();
        let end = {
            let work = async {
                if scheduler {
                    store::trigger(&pool, &clients, deadline, &mut turn).await
                } else {
                    advance(&pool, &clients, deadline, &mut turn).await
                }
            };
            match timeout_at(deadline, work).await {
                Ok(result) => Ended::Returned(result),
                Err(_) => Ended::Elapsed,
            }
        };
        if finish(scheduler, &mut turn, end) {
            continue;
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

#[cfg(test)]
mod tests {
    use std::{
        io::Write,
        sync::{Arc, Mutex},
    };

    use serde_json::Value;
    use tracing_subscriber::fmt::MakeWriter;

    use super::*;

    #[derive(Clone, Default)]
    struct Capture(Arc<Mutex<Vec<u8>>>);

    struct Writer<'a>(std::sync::MutexGuard<'a, Vec<u8>>);

    impl Write for Writer<'_> {
        fn write(&mut self, data: &[u8]) -> std::io::Result<usize> {
            self.0.extend_from_slice(data);
            Ok(data.len())
        }

        fn flush(&mut self) -> std::io::Result<()> {
            Ok(())
        }
    }

    impl<'a> MakeWriter<'a> for Capture {
        type Writer = Writer<'a>;

        fn make_writer(&'a self) -> Self::Writer {
            Writer(self.0.lock().unwrap())
        }
    }

    fn failure(event: &Value) -> &Value {
        assert_eq!(event["level"], "WARN");
        &event["fields"]
    }

    #[test]
    fn failure_log_records_stage_and_identifiers() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let mut turn = Turn {
            stage: Stage::Authorize,
            run_id: Some("run".into()),
            ..Turn::default()
        };
        tracing::subscriber::with_default(subscriber, || {
            assert!(!finish(
                false,
                &mut turn,
                Ended::Returned(Err("upstream private".into()))
            ));
        });
        let bytes = capture.0.lock().unwrap().clone();
        let event: Value = serde_json::from_slice(&bytes).unwrap();
        let fields = failure(&event);
        assert_eq!(fields["message"], "sandflow_worker_failed");
        assert_eq!(fields["stage"], "authorize");
        assert_eq!(fields["run_id"], "run");
        assert_eq!(fields["scheduler"], false);
        assert!(!String::from_utf8_lossy(&bytes).contains("private"));
    }

    #[test]
    fn timeout_log_is_distinct_and_keeps_identifiers() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let mut turn = Turn {
            stage: Stage::Prepare,
            workflow_id: Some("workflow".into()),
            ..Turn::default()
        };
        tracing::subscriber::with_default(subscriber, || {
            assert!(!finish(true, &mut turn, Ended::Elapsed));
        });
        let bytes = capture.0.lock().unwrap().clone();
        let event: Value = serde_json::from_slice(&bytes).unwrap();
        let fields = failure(&event);
        assert_eq!(fields["message"], "sandflow_worker_failed");
        assert_eq!(fields["stage"], "timeout");
        assert_eq!(fields["workflow_id"], "workflow");
        assert_eq!(fields["scheduler"], true);
    }

    #[test]
    fn deferred_authorization_failure_logs_and_continues() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let mut turn = Turn {
            stage: Stage::Authorize,
            run_id: Some("run".into()),
            failed: true,
            ..Turn::default()
        };
        tracing::subscriber::with_default(subscriber, || {
            assert!(finish(false, &mut turn, Ended::Returned(Ok(true))));
        });
        let bytes = capture.0.lock().unwrap().clone();
        let event: Value = serde_json::from_slice(&bytes).unwrap();
        let fields = failure(&event);
        assert_eq!(fields["stage"], "authorize");
        assert_eq!(fields["run_id"], "run");
    }
}
