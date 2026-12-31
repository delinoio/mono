// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::Utc;
use serde_json::json;

use super::*;
use crate::decision::Operation;

mod replay_surrogates;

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
fn replay_normalizes_unpaired_surrogates_in_operations() {
    let mut run = fresh(Mode::Typescript);
    let line = r#"sandflow:{"step":{"ordinal":1,"kind":"agent","name":"Review \ud83d","group":"Batch \udC00","payload":{"prompt":"ok \ud83d"}}}"#;
    let decision = replay::decode(&run, line.as_bytes()).unwrap();
    consume(
        &mut run,
        0,
        Response {
            output: Some(decision),
            ..Response::default()
        },
    );
    assert_eq!(run.prepare(run.updated_at).unwrap(), [1]);
    assert_eq!(run.steps[1].name, "Review �");
    assert_eq!(run.steps[1].group, "Batch �");
    let payload: serde_json::Value =
        serde_json::from_str(run.steps[1].payload.as_ref().unwrap().get()).unwrap();
    assert_eq!(payload["prompt"], "ok �");
    consume(
        &mut run,
        1,
        Response {
            output: Some(encode(json!({"text":"Reviewed","sessionId":"session"}))),
            ..Response::default()
        },
    );

    let terminal = r#""output \ud800""#;
    let journal = format!("{line}\nsandflow:{{\"output\":{terminal}}}\n");
    assert!(replay::decode(&run, journal.as_bytes()).is_some());
    run.steps[1].payload = serde_json::from_str(r#"{"prompt":"ok \ud83d"}"#).unwrap();
    run = restore(&run);
    assert!(replay::decode(&run, journal.replace("ok ", "changed ").as_bytes()).is_none());
    let output = replay::decode(&run, journal.as_bytes());
    assert!(run.prepare(run.updated_at).unwrap().is_empty());
    consume(
        &mut run,
        2,
        Response {
            output,
            ..Response::default()
        },
    );
    assert_eq!(run.status, Status::Succeeded);
    assert_eq!(run.output.unwrap().get(), terminal);
}

#[test]
fn reject_invalid_decisions_before_dispatch() {
    for bad in [
        json!({"done":true}),
        json!({"done":true,"output":1,"memory":"bad\0memory"}),
        json!({"done":true,"output":null,"allowDelegation":true}),
        json!({"steps":[]}),
        json!({"steps":[{"name":"first","kind":"agent","payload":{"prompt":"go"}},{"name":"second","kind":"manager","payload":{"prompt":"plan"}}]}),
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

fn prompt_step(kind: Kind, name: String, value: &str, now: chrono::DateTime<Utc>) -> Step {
    let mut step = Step::new(kind, &name, now);
    step.result = Some(encode(value));
    step
}

#[test]
fn manager_prompt_keeps_every_latest_batch_result_within_preview_budget() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.manager_session_id = "manager".into();
    run.steps.clear();
    run.steps.push(Step::new(Kind::Manager, "previous", now));
    for i in 0..128 {
        run.steps.push(prompt_step(
            Kind::Agent,
            format!("step-{i:03}-{}", "a&<b".repeat(60)),
            &"x".repeat(20 << 10),
            now,
        ));
    }
    run.steps.push(Step::new(Kind::Manager, "current", now));

    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    let results = context["latest_results_newest_first"].as_array().unwrap();
    assert_eq!(results.len(), 128);
    for (i, result) in results.iter().enumerate() {
        assert_eq!(
            result["name"],
            format!("step-{:03}-{}", 127 - i, "a&<b".repeat(60))
        );
    }
    let evidence = encode(json!({
        "latest_results_newest_first": results
    }));
    let total = crate::decision::prompt_json_size(&evidence);
    assert!(total <= 128 << 10, "serialized evidence used {total} bytes");
}

#[test]
fn manager_prompt_counts_escaped_names() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.steps.clear();
    run.steps.push(Step::new(Kind::Manager, "previous", now));
    let name = format!("{}{}", "&".repeat(130), "a".repeat(126));
    let op = Operation {
        ordinal: 1,
        kind: Kind::Agent,
        name: name.clone(),
        payload: encode(json!({"prompt":"work"})),
        retries: 0,
        group: String::new(),
        parent: 0,
    };
    assert!(op.valid());
    for _ in 0..128 {
        run.steps.push(prompt_step(
            Kind::Agent,
            name.clone(),
            &"x".repeat(128),
            now,
        ));
    }
    run.steps.push(Step::new(Kind::Manager, "current", now));

    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    let results = context["latest_results_newest_first"].as_array().unwrap();
    assert_eq!(results.len(), 128);
    assert!(results.iter().all(|item| item["name"] == name));
    assert!(results.iter().all(|item| item["name_truncated"].is_null()));
    let evidence = encode(json!({"latest_results_newest_first": results}));
    assert!(crate::decision::prompt_json_size(&evidence) <= 128 << 10);
}

#[test]
fn manager_prompt_bounds_names_when_names_alone_exceed_budget() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.steps.clear();
    run.steps.push(Step::new(Kind::Manager, "previous", now));
    let name = "\u{0001}".repeat(256);
    let op = Operation {
        ordinal: 1,
        kind: Kind::Agent,
        name: name.clone(),
        payload: encode(json!({"prompt":"work"})),
        retries: 0,
        group: String::new(),
        parent: 0,
    };
    assert!(op.valid());
    for _ in 0..128 {
        run.steps
            .push(prompt_step(Kind::Agent, name.clone(), "ok", now));
    }
    run.steps.push(Step::new(Kind::Manager, "current", now));

    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    let results = context["latest_results_newest_first"].as_array().unwrap();
    assert_eq!(results.len(), 128);
    assert!(results.iter().all(|item| item["name_truncated"] == true));
    assert!(
        results
            .iter()
            .all(|item| item["name"].as_str().unwrap().ends_with('…'))
    );
    let evidence = encode(json!({"latest_results_newest_first": results}));
    assert!(crate::decision::prompt_json_size(&evidence) <= 128 << 10);
}

#[test]
fn fresh_manager_prompt_counts_omitted_earlier_results() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.steps.clear();
    run.steps
        .push(Step::new(Kind::Manager, "older controller", now));
    for i in 0..4 {
        run.steps.push(prompt_step(
            Kind::Agent,
            format!("older-{i}"),
            &"o".repeat(20 << 10),
            now,
        ));
    }
    run.steps
        .push(Step::new(Kind::Manager, "latest controller", now));
    for i in 0..10 {
        run.steps.push(prompt_step(
            Kind::Command,
            format!("latest-{i}"),
            &"n".repeat(20 << 10),
            now,
        ));
    }
    run.steps.push(Step::new(Kind::Manager, "retry", now));

    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    assert_eq!(context["omitted_earlier_results"], 4);
    let latest = context["latest_results_newest_first"].as_array().unwrap();
    assert_eq!(latest.len(), 10);
    assert_eq!(latest[0]["name"], "latest-9");
    assert_eq!(latest[9]["name"], "latest-0");
}

#[test]
fn fresh_manager_prompt_uses_remaining_budget_for_earlier_results() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.steps.clear();
    run.steps
        .push(Step::new(Kind::Manager, "older controller", now));
    for i in 0..9 {
        run.steps.push(prompt_step(
            Kind::Agent,
            format!("older-{i}"),
            &"o".repeat(20 << 10),
            now,
        ));
    }
    run.steps
        .push(Step::new(Kind::Manager, "latest controller", now));
    for i in 0..2 {
        run.steps
            .push(prompt_step(Kind::Command, format!("latest-{i}"), "ok", now));
    }
    run.steps.push(Step::new(Kind::Manager, "retry", now));

    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    let latest = context["latest_results_newest_first"].as_array().unwrap();
    assert!(latest.len() > 2);
    assert_eq!(latest[0]["name"], "latest-1");
    assert_eq!(latest[1]["name"], "latest-0");
    assert!(context["omitted_earlier_results"].as_u64().unwrap() > 0);
}

#[test]
fn small_manager_batch_includes_the_complete_result() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    run.steps.clear();
    run.steps
        .push(prompt_step(Kind::Agent, "small".into(), "ok", now));
    run.steps.push(Step::new(Kind::Manager, "current", now));
    let expected = encode(json!({
        "constraints": "",
        "goal": "export default async function run() {}",
        "input": null,
        "latest_results_newest_first": [{
            "kind": "agent",
            "name": "small",
            "result": "ok"
        }],
        "workflow_memory": ""
    }));
    assert_eq!(
        run.prompt(),
        format!("{}{}", include_str!("manager.txt"), expected.get())
    );
}

#[test]
fn manager_always_bounds_serialized_previews() {
    let now = Utc::now();
    let mut run = fresh(Mode::Goal);
    let context = |r: &Run| -> serde_json::Value {
        serde_json::from_str(
            r.prompt()
                .strip_prefix(include_str!("manager.txt"))
                .unwrap(),
        )
        .unwrap()
    };
    assert_eq!(context(&run)["latest_results_newest_first"], json!([]));
    let mut step = prompt_step(Kind::Agent, "verified".into(), &"\"".repeat(20000), now);
    step.current().manual = true;
    run.steps.push(step);
    run.steps.push(Step::new(Kind::Manager, "retry", now));
    let item = &context(&run)["latest_results_newest_first"][0];
    assert_eq!(item["owner_supplied"], true);
    assert_eq!(item["result"]["note"], "Result truncated.");
    assert!(encode(&item["result"]).get().len() <= 16 << 10);
}

#[test]
fn replay_rejects_divergence_and_unawaited_work() {
    let mut run = fresh(Mode::Typescript);
    let step = r#"sandflow:{"step":{"ordinal":1,"kind":"command","name":"Check","payload":{"command":["ls"]},"retries":1}}"#;
    let end = r#"sandflow:{"output":false}"#;
    let journal = format!("{step}\n{end}");
    assert!(replay::decode(&run, journal.as_bytes()).is_none());
    let decision = replay::decode(&run, step.as_bytes()).unwrap();
    consume(
        &mut run,
        0,
        Response {
            output: Some(decision),
            ..Default::default()
        },
    );
    run.steps[1].current().manual = true;
    let now = run.updated_at;
    run.steps[1].finish(
        now,
        encode(json!({"exitCode":0,"stdout":"verified","stderr":""})),
    );
    run.schedule(now);
    run = restore(&run);
    assert!(run.prepare(now).unwrap().is_empty());
    assert_eq!(run.prepare(now).unwrap(), [2]);
    assert!(replay::program(&run).unwrap().contains("verified"));
    for bad in [
        String::new(),
        step.to_string(),
        end.to_string(),
        format!("{step}\n{step}"),
        journal.replace("ls", "date"),
        journal.replace("Check", "Other"),
        journal.replace(r#""retries":1"#, r#""retries":0"#),
        format!("{journal}\n{end}"),
        format!("{step}\nfailed"),
        format!("{step}\nsandflow:{{\"output\":0,\"unknown\":5}}"),
    ] {
        assert!(
            replay::decode(&run, bad.as_bytes()).is_none(),
            "accepted {bad}"
        );
    }
    let output = replay::decode(&run, journal.as_bytes());
    consume(
        &mut run,
        2,
        Response {
            output,
            ..Default::default()
        },
    );
    assert_eq!(run.status, Status::Succeeded);
    assert_eq!(run.output.unwrap().get(), "false");
}

#[test]
fn journal_enforces_operation_limits() {
    let mut run = fresh(Mode::Typescript);
    run.definition.source = "export const workflow = 5".into();
    assert!(replay::program(&run).is_none());
    for (kind, payload, valid) in [
        ("agent", json!({"prompt":"help"}), true),
        ("approval", json!({"prompt":" "}), false),
        ("event", json!({"event":"ready"}), true),
        ("command", json!({"command":["echo",""]}), true),
        ("command", json!({"command":["echo",null]}), false),
        ("command", json!({"command":["echo","\0"]}), false),
        (
            "command",
            json!({"command":["echo"],"actor":"other"}),
            false,
        ),
        ("sleep", json!({"ms":1}), true),
        ("sleep", json!({"ms":1.5}), false),
        ("sleep", json!({"ms":null}), false),
        ("sleep", json!({"ms":31536000001_u64}), false),
        ("manager", json!({"prompt":"plan"}), false),
    ] {
        let line = json!({"step":{"ordinal":1,"kind":kind,"name":"Task","payload":payload}});
        assert_eq!(
            replay::decode(&run, format!("sandflow:{line}").as_bytes()).is_some(),
            valid,
            "{line}"
        );
    }
}

#[test]
fn batch_preserves_grouping_and_waits_for_owner_after_sleep() {
    let mut run = fresh(Mode::Typescript);
    decide(
        &mut run,
        json!({"steps":[
            {"ordinal":1,"kind":"sleep","name":"Delay","payload":{"ms":200}},
            {"ordinal":2,"kind":"approval","name":"Check","group":"batch","parent":1,"payload":{"prompt":"Ship?"}},
            {"ordinal":3,"kind":"event","name":"Check","group":"batch","parent":1,"payload":{"event":"Ready"}}
        ]}),
    );
    let wake = run.updated_at + Duration::milliseconds(200);
    assert_eq!(run.wake_at, Some(wake));
    assert_eq!(run.steps[2].parent_id, run.steps[1].id);
    assert_eq!(run.steps[2].group_id, run.steps[3].group_id);
    assert_ne!(run.steps[2].id, run.steps[3].id);
    assert!(
        run.prepare(wake - Duration::milliseconds(1))
            .unwrap()
            .is_empty()
    );
    assert_eq!(run.steps[1].status, Status::Waiting);
    assert!(run.prepare(wake).unwrap().is_empty());
    assert_eq!(run.steps[1].status, Status::Succeeded);
    assert_eq!(run.status, Status::Waiting);
    assert_eq!(run.wake_at, None);
}

#[test]
fn manager_uses_spare_space_for_uneven_results() {
    let mut run = fresh(Mode::Goal);
    let now = run.updated_at;
    let large = "x".repeat(15 << 10);
    for i in 0..20 {
        run.steps.push(prompt_step(
            Kind::Agent,
            format!("step-{i}"),
            if i == 0 { &large } else { "ok" },
            now,
        ));
    }
    run.steps.push(Step::new(Kind::Manager, "current", now));
    let prompt = run.prompt();
    let context: serde_json::Value =
        serde_json::from_str(prompt.strip_prefix(include_str!("manager.txt")).unwrap()).unwrap();
    assert_eq!(
        context["latest_results_newest_first"][19]["result"]
            .as_str()
            .map(str::len),
        Some(large.len())
    );
}

#[test]
fn missing_executor_output_cannot_complete_a_paid_step() {
    for (kind, payload) in [
        ("command", json!({"command":["ls"]})),
        ("agent", json!({"prompt":"review"})),
    ] {
        let mut run = fresh(Mode::Typescript);
        decide(
            &mut run,
            json!({"steps":[{"ordinal":1,"kind":kind,"name":"work","payload":payload}]}),
        );
        consume(&mut run, 1, Response::default());
        assert_eq!(run.status, Status::Paused);
        assert_eq!(run.steps[1].status, Status::Paused);
        assert!(run.steps[1].result.is_none());
    }
}

#[test]
fn native_replay_checks_nested_values_and_manager_boundaries() {
    let mut run = fresh(Mode::Typescript);
    let op = json!({"kind":"sandbox_provision","name":"guest","ordinal":1,"payload":{"labels":{"a":"b"},"placement":{"arch":"arm64"}}});
    let line = format!("sandflow:{}", json!({"step":op}));
    let decision = replay::decode(&run, line.as_bytes()).unwrap();
    consume(
        &mut run,
        0,
        Response {
            output: Some(decision),
            ..Default::default()
        },
    );
    consume(
        &mut run,
        1,
        Response {
            output: Some(encode(json!({"sandboxId":"guest"}))),
            ..Default::default()
        },
    );
    let journal = format!("{line}\nsandflow:{{\"output\":null}}");
    assert!(replay::decode(&run, journal.as_bytes()).is_some());
    assert!(replay::decode(&run, journal.replace("arm64", "amd64").as_bytes()).is_none());
    for op in [
        op,
        json!({"kind":"agent","name":"work","payload":{"crew":true,"prompt":"test","vendor":"openai_codex"}}),
    ] {
        let mut goal = fresh(Mode::Goal);
        decide(&mut goal, json!({"steps":[op]}));
        assert_eq!(goal.status, Status::Paused);
        assert_eq!(goal.steps.len(), 1);
    }
    let mut call: Operation = serde_json::from_value(
        json!({"kind":"devices_list","name":"inventory","ordinal":4096,"payload":{}}),
    )
    .unwrap();
    assert!(call.valid());
    call.ordinal += 1;
    assert!(!call.valid());
}

#[test]
fn paid_operations_exclude_housekeeping_and_controller_turns() {
    for kind in [
        Kind::Command,
        Kind::Agent,
        Kind::SandboxExec,
        Kind::CrewSend,
        Kind::SandboxProvision,
        Kind::SandboxSnapshot,
    ] {
        assert!(kind.billable());
    }
    for kind in [
        Kind::Script,
        Kind::Manager,
        Kind::DevicesList,
        Kind::SandboxReadFile,
        Kind::SandboxWriteFile,
        Kind::SandboxPause,
        Kind::SandboxResume,
        Kind::SandboxRelease,
        Kind::Sleep,
        Kind::Approval,
        Kind::Event,
    ] {
        assert!(!kind.billable());
    }
}
