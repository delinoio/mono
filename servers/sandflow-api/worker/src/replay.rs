// SPDX-License-Identifier: FSL-1.1-ALv2

use std::{borrow::Cow, sync::LazyLock};

use regex::Regex;
use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;

use crate::{Json, Run, decision::Operation, encode, state::present};

static ENTRY: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"^(?:(?:\s+|//[^\n]*\n|/\*(?s:.*?)\*/))*export\s+default\s+(async\b)").unwrap()
});

static SURROGATE_ESCAPES: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(
        r"(?x)
        \\\\ |
        \\u(?i:d[89ab][0-9a-f]{2})\\u(?i:d[c-f][0-9a-f]{2}) |
        (?P<unpaired>\\u(?i:d[89a-f][0-9a-f]{2}))",
    )
    .unwrap()
});

fn normalize_surrogates(json: &str) -> Cow<'_, str> {
    let mut unpaired = SURROGATE_ESCAPES
        .captures_iter(json)
        .filter_map(|captures| captures.name("unpaired"));
    let Some(first) = unpaired.next() else {
        return Cow::Borrowed(json);
    };
    let mut normalized = String::with_capacity(json.len());
    let mut offset = 0;
    for escape in std::iter::once(first).chain(unpaired) {
        normalized.push_str(&json[offset..escape.start()]);
        normalized.push_str(r"\ufffd");
        offset = escape.end();
    }
    normalized.push_str(&json[offset..]);
    Cow::Owned(normalized)
}

pub fn program(run: &Run) -> Option<String> {
    let source = &run.definition.source;
    let start = ENTRY.captures(source)?.get(1)?.start();
    #[derive(Serialize)]
    struct Outcome<'a> {
        #[serde(rename = "moreInBatch")]
        more: bool,
        result: &'a RawValue,
    }
    let mut history = vec![];
    for (i, s) in run.steps.iter().enumerate() {
        if s.ordinal == 0 {
            continue;
        }
        if s.ordinal != history.len() + 1 {
            return None;
        }
        history.push(Outcome {
            more: run.steps.get(i + 1).is_some_and(|s| s.ordinal != 0),
            result: s.result.as_deref()?,
        });
    }
    #[derive(Serialize)]
    struct Data<'a> {
        input: &'a RawValue,
        history: Vec<Outcome<'a>>,
    }
    let data = encode(Data {
        input: &run.input,
        history,
    });
    let quoted = encode(data.get());
    Some(format!(
        "const __sandflowData = JSON.parse({});\n{}\nconst __sandflowWorkflow = \
         {}\n;__sandflowRun(__sandflowWorkflow);\n",
        quoted.get(),
        include_str!("../../internal/sje/runtime.ts"),
        &source[start..]
    ))
}

// Validate the complete prefix before returning even the first fresh operation.
pub fn decode(run: &Run, stdout: &[u8]) -> Option<Json> {
    if stdout.len() > 4 << 20 {
        return None;
    }
    #[derive(Deserialize)]
    #[serde(deny_unknown_fields)]
    struct Entry {
        step: Option<Json>,
        #[serde(default, deserialize_with = "present")]
        output: Option<Json>,
    }
    #[derive(Serialize)]
    struct Decision {
        done: bool,
        steps: Vec<Operation>,
        output: Option<Json>,
    }
    let mut history = run.steps.iter().filter(|s| s.ordinal != 0);
    let mut steps = vec![];
    let mut output = None;
    for (i, line) in std::str::from_utf8(stdout).ok()?.lines().enumerate() {
        if output.is_some() {
            return None;
        }
        let entry: Entry = serde_json::from_str(line.trim().strip_prefix("sandflow:")?).ok()?;
        let step = entry
            .step
            .map(|raw| serde_json::from_str::<Operation>(&normalize_surrogates(raw.get())))
            .transpose()
            .ok()?;
        match (step, entry.output) {
            (None, Some(value)) => output = Some(value),
            (Some(op), None) if op.ordinal == i + 1 && op.valid() => {
                if let Some(s) = history.next() {
                    if s.ordinal != op.ordinal
                        || s.kind != op.kind
                        || s.name != op.name
                        || s.retries != op.retries
                        || s.group != op.group
                        || s.parent != op.parent
                        || !same_payload(s.payload.as_ref()?, &op.payload)
                    {
                        return None;
                    }
                } else {
                    if steps.len() == 128 {
                        return None;
                    }
                    steps.push(op);
                }
            }
            _ => return None,
        }
    }
    if history.next().is_some() || output.is_some() != steps.is_empty() {
        return None;
    }
    Some(encode(Decision {
        done: output.is_some(),
        steps,
        output,
    }))
}

// Valid SDK payloads contain one string, string array or bounded integer.
// Go may escape HTML characters when saving the same payload.
fn same_payload(recorded: &RawValue, current: &RawValue) -> bool {
    let Ok(recorded) =
        serde_json::from_str::<serde_json::Value>(&normalize_surrogates(recorded.get()))
    else {
        return false;
    };
    serde_json::from_str::<serde_json::Value>(current.get())
        .is_ok_and(|current| current == recorded)
}
