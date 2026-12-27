// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::Utc;
use serde_json::json;

use super::*;

fn fresh(mode: Mode) -> Run {
    Run::new(
        "workflow".into(),
        Definition {
            mode,
            source: "export default async function run() {}".into(),
            constraints: String::new(),
            allow_delegation: false,
        },
        String::new(),
        Utc::now(),
    )
}
fn restore(run: &Run) -> Run {
    serde_json::from_str(encode(run).get()).unwrap()
}
fn consume(run: &mut Run, i: usize, response: Response) {
    run.consume(i, response, run.updated_at);
    run.schedule(run.updated_at);
    *run = restore(run);
}
fn decide(run: &mut Run, decision: serde_json::Value) {
    consume(
        run,
        0,
        Response {
            output: Some(encode(decision)),
            ..Response::default()
        },
    );
}

#[test]
fn approval_is_durable_and_only_releases_the_approved_batch() {
    for approved in [false, true] {
        let mut run = fresh(Mode::Goal);
        decide(
            &mut run,
            json!({"steps":[{"name":"Work","kind":"command","payload":{"command":["echo","x"]}}]}),
        );
        assert!(run.steps[1].gate);
        assert_eq!(run.status, Status::Waiting);
        assert!(run.wake_at.is_none());
        let now = run.updated_at;
        run.steps[1].finish(now, encode(approved));
        run.schedule(now);
        assert!(run.prepare(now).unwrap().is_empty());
        assert_eq!(
            run.steps[2].kind,
            if approved {
                Kind::Command
            } else {
                Kind::Manager
            }
        );
        assert_eq!(restore(&run).prepare(now).unwrap(), [2]);
    }
}

#[test]
fn retries_preserve_siblings_and_poll_state() {
    let mut run = fresh(Mode::Typescript);
    let ops:Vec<_>=(1..=10).map(|i|json!({"name":"same","kind":"agent","ordinal":i,"retries":1,"payload":{"prompt":"a"}})).collect();
    decide(&mut run, json!({"steps":ops}));
    let now = run.updated_at;
    assert_eq!(run.prepare(now).unwrap(), (1..=8).collect::<Vec<_>>());
    let id = run.steps[1].latest().id.clone();
    consume(&mut run, 1, Response::failed("failure"));
    assert_ne!(run.steps[1].latest().id, id);
    for i in 2..=8 {
        consume(
            &mut run,
            i,
            Response {
                pending: true,
                state: Some(encode(json!({"Cursor":2}))),
                ..Response::default()
            },
        );
    }
    assert_eq!(
        run.prepare(now + Duration::seconds(3)).unwrap(),
        [1, 9, 10, 2, 3, 4, 5, 6]
    );
    assert_eq!(
        run.steps[2].latest().state.as_ref().unwrap().get(),
        r#"{"Cursor":2}"#
    );
    consume(&mut run, 1, Response::failed("again"));
    assert_eq!(run.status, Status::Paused);
    assert!(run.prepare(now).unwrap().is_empty());
}

#[test]
fn replay_checks_every_operation_and_retains_null() {
    let mut run = fresh(Mode::Typescript);
    let line =
        r#"sandflow:{"step":{"ordinal":1,"kind":"sleep","name":"Sleep","payload":{"ms":0}}}"#;
    let decision = replay::decode(&run, line.as_bytes()).unwrap();
    consume(
        &mut run,
        0,
        Response {
            output: Some(decision),
            ..Response::default()
        },
    );
    run.prepare(run.updated_at).unwrap();
    run = restore(&run);
    assert_eq!(run.steps[1].result.as_ref().unwrap().get(), "null");
    assert!(replay::program(&run).unwrap().contains("JSON.parse("));
    let end = r#"sandflow:{"output":null}"#;
    assert!(replay::decode(&run, end.as_bytes()).is_none());
    let journal = format!("{line}\n{end}\n");
    assert!(replay::decode(&run, journal.replace("Sleep", "Changed").as_bytes()).is_none());
    let output = replay::decode(&run, journal.as_bytes());
    consume(
        &mut run,
        2,
        Response {
            output,
            ..Response::default()
        },
    );
    assert_eq!(run.status, Status::Succeeded);
    assert_eq!(run.output.unwrap().get(), "null");
}

#[test]
fn reject_invalid_decisions_before_dispatch() {
    for bad in [
        json!({"done":true}),
        json!({"done":true,"output":null,"memory":""}),
        json!({"steps":[{"name":"x","kind":"command","payload":{"command":["x"],"user":"other"}}]}),
        json!({"steps":[{"name":"x","kind":"manager","payload":{"prompt":"x"}}]}),
    ] {
        let mut run = fresh(Mode::Goal);
        decide(&mut run, bad);
        assert_eq!(run.status, Status::Paused);
        assert_eq!(run.steps.len(), 1);
    }
}

#[test]
fn continue_go_execution_without_changing_identity_or_input() {
    let fixture = include_str!("../testdata/continuation.txt");
    let mut e: Execution = serde_json::from_str(fixture).unwrap();
    assert_eq!(
        encode(&e)
            .get()
            .replace('<', "\\u003c")
            .replace('>', "\\u003e"),
        fixture.trim()
    );
    let run = &mut e.run;
    assert_eq!(run.prepare(run.updated_at).unwrap(), [0]);
    assert!(run.prompt().contains(r#""goal":"Read \u003cfile\u003e""#));
    assert_eq!(run.steps[0].latest().session_id, "session");
    decide(run, json!({"done":true,"output":null}));
    assert_eq!(run.steps[0].latest().id, "attempt");
    assert_eq!(run.status, Status::Succeeded);
    assert_eq!(run.output.as_ref().unwrap().get(), "null");
}
