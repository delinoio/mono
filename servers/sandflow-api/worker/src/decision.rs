// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::Duration;
use serde::{Deserialize, Serialize};
use serde_json::json;

use crate::{Json, Kind, Mode, Run, Status, Step, Time, encode, state::present};

#[derive(Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Operation {
    #[serde(default)]
    pub ordinal: usize,
    pub kind: Kind,
    pub name: String,
    pub payload: Json,
    #[serde(default)]
    pub retries: u8,
    #[serde(default)]
    pub group: String,
    #[serde(default)]
    pub parent: usize,
}

#[derive(Clone, Serialize)]
struct ManagerEvidence {
    kind: Kind,
    name: String,
    result: Json,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    owner_supplied: bool,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    name_truncated: bool,
}

fn prompt_json_string(value: &Json) -> String {
    value
        .get()
        .replace('&', "\\u0026")
        .replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029")
}

pub(crate) fn prompt_json_size(value: &Json) -> usize {
    prompt_json_string(value).len()
}

fn evidence_budget_size(items: &[ManagerEvidence]) -> usize {
    prompt_json_size(&encode(json!({"latest_results_newest_first": items})))
}

fn bounded_name(name: &str, limit: usize) -> (String, bool) {
    if prompt_json_size(&encode(name)) <= limit {
        return (name.into(), false);
    }
    let marker = "…";
    let mut best = if prompt_json_size(&encode(marker)) <= limit {
        marker.to_owned()
    } else {
        String::new()
    };
    for (end, ch) in name.char_indices() {
        let candidate = format!("{}{}", &name[..end + ch.len_utf8()], marker);
        if prompt_json_size(&encode(&candidate)) > limit {
            break;
        }
        best = candidate;
    }
    (best, true)
}

fn fit_evidence_names(items: &mut [ManagerEvidence], budget: usize) {
    if evidence_budget_size(items) <= budget {
        return;
    }
    let mut base = items.to_vec();
    for item in &mut base {
        item.name.clear();
        item.name_truncated = true;
    }
    let base_size = evidence_budget_size(&base);
    let limit = if !items.is_empty() && base_size <= budget {
        2 + (budget - base_size) / items.len()
    } else {
        2
    };
    for item in items {
        let (name, truncated) = bounded_name(&item.name, limit);
        item.name = name;
        item.name_truncated = truncated;
    }
}

fn text(s: &str) -> bool {
    !s.trim().is_empty() && !s.contains('\0')
}
fn named(s: &str) -> bool {
    s.len() <= 256 && text(s)
}

impl Operation {
    pub fn valid(&self) -> bool {
        if !(1..=1024).contains(&self.ordinal)
            || self.parent >= self.ordinal
            || self.retries > 10
            || !named(&self.name)
            || (!self.group.is_empty() && !named(&self.group))
            || self.payload.get().len() > 256 << 10
        {
            return false;
        }
        #[derive(Deserialize)]
        #[serde(rename_all = "lowercase")]
        enum Payload {
            Command(Vec<String>),
            Prompt(String),
            Event(String),
            Ms(u64),
        }
        match (self.kind, serde_json::from_str(self.payload.get())) {
            (Kind::Command, Ok(Payload::Command(args))) => {
                args.first().is_some_and(|s| text(s)) && args.iter().all(|s| !s.contains('\0'))
            }
            (Kind::Agent | Kind::Approval, Ok(Payload::Prompt(s))) => text(&s),
            (Kind::Event, Ok(Payload::Event(s))) => named(&s),
            (Kind::Sleep, Ok(Payload::Ms(ms))) => ms <= 365 * 24 * 3600 * 1000,
            _ => false,
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Decision {
    #[serde(default)]
    done: bool,
    #[serde(default, deserialize_with = "present")]
    output: Option<Json>,
    memory: Option<String>,
    steps: Option<Vec<Operation>>,
}

const INVALID: &str = "Invalid workflow decision.";
const INVALID_BATCH: &str =
    "Invalid workflow operations. Check the step kinds, parameters and limits.";

impl Run {
    pub(crate) fn decision(
        &mut self,
        index: usize,
        output: Option<Json>,
        state: Option<Json>,
        now: Time,
    ) -> Result<(), &'static str> {
        let raw = output.ok_or(INVALID)?;
        let d: Decision = serde_json::from_str(raw.get()).map_err(|_| INVALID)?;
        let mut ops = d.steps.unwrap_or_default();
        let controller = &self.steps[index];
        let manager = controller.kind == Kind::Manager;
        if d.done != ops.is_empty()
            || d.memory.as_ref().is_some_and(|s| {
                !manager || !d.done || s.is_empty() || s.len() > 65536 || s.contains('\0')
            })
        {
            return Err(INVALID);
        }
        if d.done {
            self.output = Some(d.output.ok_or(INVALID)?);
            if let Some(mem) = d.memory {
                self.memory = mem;
            }
            self.status = Status::Succeeded;
            self.steps[index].finish(now, raw);
            return Ok(());
        }
        let mut steps = self.batch(&controller.id, &mut ops, now)?;
        if manager {
            self.manager_session_id
                .clone_from(&controller.latest().session_id);
            self.manager_state = state;
            if !self.definition.allow_delegation
                && ops
                    .iter()
                    .any(|o| matches!(o.kind, Kind::Command | Kind::Agent))
            {
                let mut gate = Step::new(Kind::Approval, "Authorize proposed work", now);
                gate.gate = true;
                gate.parent_id.clone_from(&controller.id);
                gate.status = Status::Waiting;
                #[derive(Serialize)]
                struct Gate<'a> {
                    prompt: &'a str,
                    steps: Vec<Operation>,
                }
                gate.payload = Some(encode(Gate {
                    prompt: "Run this batch?",
                    steps: ops,
                }));
                steps = vec![gate];
            }
        }
        self.steps[index].finish(now, raw);
        self.steps.extend(steps);
        Ok(())
    }

    pub(crate) fn approved(&mut self, now: Time) -> Result<(), &'static str> {
        let [.., controller, gate] = self.steps.as_slice() else {
            return Err(INVALID);
        };
        if controller.kind != Kind::Manager || controller.id != gate.parent_id {
            return Err(INVALID);
        }
        let d: Decision = serde_json::from_str(controller.result.as_ref().ok_or(INVALID)?.get())
            .map_err(|_| INVALID)?;
        let steps = self.batch(&controller.id, &mut d.steps.ok_or(INVALID)?, now)?;
        self.steps.extend(steps);
        Ok(())
    }

    fn batch(
        &self,
        controller: &str,
        ops: &mut [Operation],
        now: Time,
    ) -> Result<Vec<Step>, &'static str> {
        if !(1..=128).contains(&ops.len()) {
            return Err(INVALID_BATCH);
        }
        let mut ids = vec![String::new()];
        ids.extend(
            self.steps
                .iter()
                .filter(|s| s.ordinal > 0)
                .map(|s| s.id.clone()),
        );
        let goal = self.definition.mode == Mode::Goal;
        let mut steps = Vec::with_capacity(ops.len());
        let parallel = ops.len() > 1;
        for op in ops {
            if goal {
                op.ordinal = ids.len();
            }
            if op.ordinal != ids.len() || !op.valid() {
                return Err(INVALID_BATCH);
            }
            let mut s = Step::new(op.kind, &op.name, now);
            s.ordinal = op.ordinal;
            s.parent = op.parent;
            s.parent_id = if goal && op.parent == 0 {
                controller.into()
            } else {
                ids[op.parent].clone()
            };
            s.group.clone_from(&op.group);
            if !op.group.is_empty() {
                s.group_id = format!("{controller}/{}", op.group);
            } else if parallel {
                s.group_id = controller.into();
            }
            s.retries = op.retries;
            s.payload = Some(op.payload.clone());
            match op.kind {
                Kind::Sleep => {
                    #[derive(Deserialize)]
                    struct Delay {
                        ms: i64,
                    }
                    let delay: Delay =
                        serde_json::from_str(op.payload.get()).map_err(|_| INVALID_BATCH)?;
                    s.wake_at = Some(now + Duration::milliseconds(delay.ms));
                    s.status = Status::Waiting;
                }
                Kind::Event | Kind::Approval => s.status = Status::Waiting,
                Kind::Agent | Kind::Command => {}
                _ => return Err(INVALID_BATCH),
            }
            ids.push(s.id.clone());
            steps.push(s);
        }
        Ok(steps)
    }

    pub fn prompt(&self) -> String {
        let mut latest = vec![];
        let mut size = 0;
        let mut all = vec![];
        let mut latest_batch = vec![];
        let mut seen_batch = false;
        for s in self.steps.iter().rev().skip(1) {
            if s.kind == Kind::Manager {
                seen_batch = true;
                if !self.manager_session_id.is_empty() {
                    break;
                }
                continue;
            }
            let result = s.result.clone().unwrap_or_else(|| encode(()));
            let full_item = ManagerEvidence {
                kind: s.kind,
                name: s.name.clone(),
                result: result.clone(),
                owner_supplied: s.latest().manual,
                name_truncated: false,
            };
            let mut legacy_result = result.clone();
            if legacy_result.get().len() > 16384 {
                legacy_result = encode(json!({
                    "preview": String::from_utf8_lossy(&legacy_result.get().as_bytes()[..16384]),
                    "note": "Result truncated."
                }));
            }
            let item = ManagerEvidence {
                kind: s.kind,
                name: s.name.clone(),
                result: legacy_result.clone(),
                owner_supplied: s.latest().manual,
                name_truncated: false,
            };
            all.push(full_item.clone());
            if !seen_batch {
                latest_batch.push(full_item);
            }
            size += legacy_result.get().len() + s.name.len();
            if size <= 128 << 10 {
                latest.push(item);
            }
        }
        let mut data = std::collections::BTreeMap::new();
        if latest.len() < all.len() || evidence_budget_size(&latest) > 128 << 10 {
            let mut base = latest_batch.clone();
            for item in &mut base {
                item.result = encode(());
            }
            let minimum_preview = prompt_json_size(&encode(json!({
                "preview": "",
                "note": "Result truncated."
            })));
            if !base.is_empty() {
                let name_budget = (128 << 10) - (minimum_preview - 4) * base.len();
                fit_evidence_names(&mut base, name_budget);
            }
            let base_size = evidence_budget_size(&base);
            let mut per_result = 4usize;
            if !latest_batch.is_empty() && base_size <= 128 << 10 {
                per_result += ((128 << 10) - base_size) / latest_batch.len();
            }
            per_result = per_result.min(16 << 10);
            latest.clear();
            for (mut item, original) in base.into_iter().zip(latest_batch.iter()) {
                item.result =
                    bounded_result(&original.result, per_result).unwrap_or_else(|| encode(()));
                latest.push(item);
            }
            let mut omitted_earlier = 0;
            if self.manager_session_id.is_empty() {
                let older = &all[latest_batch.len()..];
                let mut included = 0;
                for mut item in older.iter().cloned() {
                    let result = item.result.clone();
                    let mut base = latest.clone();
                    item.result = encode(());
                    item.name_truncated = false;
                    base.push(item.clone());
                    let base_size = evidence_budget_size(&base);
                    if base_size > 128 << 10 {
                        break;
                    }
                    let limit = (4 + (128 << 10) - base_size).min(16 << 10);
                    let Some(result) = bounded_result(&result, limit) else {
                        break;
                    };
                    item.result = result;
                    let mut candidate = latest.clone();
                    candidate.push(item);
                    if evidence_budget_size(&candidate) > 128 << 10 {
                        break;
                    }
                    latest = candidate;
                    included += 1;
                }
                omitted_earlier = older.len() - included;
            }
            data.insert("latest_results_newest_first", encode(latest));
            if omitted_earlier > 0 {
                data.insert("omitted_earlier_results", encode(omitted_earlier));
            }
        } else {
            data.insert(
                "latest_results_newest_first",
                encode((!latest.is_empty()).then_some(latest)),
            );
        }
        if self.manager_session_id.is_empty() {
            data.insert("goal", encode(&self.definition.source));
            data.insert("constraints", encode(&self.definition.constraints));
            data.insert("workflow_memory", encode(&self.memory));
            data.insert("input", self.input.clone());
        }
        // SandCrew matches prompts byte for byte, including Go HTML escaping.
        let context = prompt_json_string(&encode(data));
        format!("{}{context}", include_str!("manager.txt"))
    }
}

fn bounded_result(result: &Json, limit: usize) -> Option<Json> {
    if prompt_json_size(result) <= limit {
        return Some(result.clone());
    }
    if limit
        < encode(json!({"preview":"","note":"Result truncated."}))
            .get()
            .len()
    {
        return None;
    }
    let raw = result.get();
    let mut end = raw.len().min(limit);
    while end > 0 {
        while !raw.is_char_boundary(end) {
            end -= 1;
        }
        let preview = encode(json!({
            "preview": &raw[..end],
            "note": "Result truncated."
        }));
        let size = prompt_json_size(&preview);
        if size <= limit {
            return Some(preview);
        }
        end = end.saturating_sub(size - limit).saturating_sub(1);
    }
    None
}
