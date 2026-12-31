// SPDX-License-Identifier: FSL-1.1-ALv2

use chrono::{DateTime, Utc};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::value::{RawValue, to_raw_value};
use uuid::Uuid;

pub type Time = DateTime<Utc>;
pub type Json = Box<RawValue>;

pub fn encode(value: impl Serialize) -> Json {
    to_raw_value(&value).expect("serializable workflow data")
}

// Go omits an unset RawMessage. An explicit JSON null is a completed
// operation's value and must survive an API intervention or a restart.
pub(crate) fn present<'de, D: Deserializer<'de>>(d: D) -> Result<Option<Json>, D::Error> {
    Json::deserialize(d).map(Some)
}

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Typescript,
    Goal,
}

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Kind {
    Manager,
    Script,
    Agent,
    Command,
    Approval,
    Sleep,
    Event,
    SandboxProvision,
    SandboxExec,
    SandboxReadFile,
    SandboxWriteFile,
    SandboxSnapshot,
    SandboxPause,
    SandboxResume,
    SandboxRelease,
    DevicesList,
    CrewSend,
}

impl Kind {
    pub fn billable(self) -> bool {
        matches!(
            self,
            Self::Command
                | Self::Agent
                | Self::CrewSend
                | Self::SandboxProvision
                | Self::SandboxExec
                | Self::SandboxSnapshot
        )
    }
}

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum Status {
    Running,
    Waiting,
    Paused,
    Succeeded,
    Cancelled,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct Execution {
    pub run: Run,
    #[serde(rename = "OrganizationID")]
    pub organization_id: String,
    #[serde(rename = "RunnerProfileID")]
    pub runner_profile_id: String,
    pub vendor: i32,
    pub memory_revision: u32,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct Definition {
    pub mode: Mode,
    pub source: String,
    pub constraints: String,
    pub allow_delegation: bool,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct Run {
    #[serde(rename = "ID")]
    pub id: String,
    #[serde(rename = "WorkflowID")]
    pub workflow_id: String,
    pub definition: Definition,
    pub input: Json,
    pub memory: String,
    pub status: Status,
    pub steps: Vec<Step>,
    pub created_at: Time,
    pub updated_at: Time,
    pub wake_at: Option<Time>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    pub output: Option<Json>,
    pub error: String,
    #[serde(rename = "ManagerSessionID")]
    pub manager_session_id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub manager_state: Option<Json>,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct Step {
    #[serde(rename = "ID")]
    pub id: String,
    pub name: String,
    #[serde(rename = "ParentID")]
    pub parent_id: String,
    #[serde(rename = "GroupID")]
    pub group_id: String,
    pub kind: Kind,
    pub status: Status,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub payload: Option<Json>,
    pub attempts: Vec<Attempt>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    pub result: Option<Json>,
    pub error: String,
    pub wake_at: Option<Time>,
    pub ordinal: usize,
    pub parent: usize,
    pub group: String,
    pub retries: u8,
    pub gate: bool,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "PascalCase", deny_unknown_fields)]
pub struct Attempt {
    #[serde(rename = "ID")]
    pub id: String,
    #[serde(rename = "DeviceID")]
    pub device_id: String,
    #[serde(rename = "SessionID")]
    pub session_id: String,
    pub error: String,
    pub manual: bool,
    pub started_at: Time,
    pub ended_at: Option<Time>,
    #[serde(
        default,
        deserialize_with = "present",
        skip_serializing_if = "Option::is_none"
    )]
    pub output: Option<Json>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub state: Option<Json>,
}

impl Attempt {
    fn new(now: Time) -> Self {
        Self {
            id: Uuid::now_v7().to_string(),
            device_id: String::new(),
            session_id: String::new(),
            error: String::new(),
            manual: false,
            started_at: now,
            ended_at: None,
            output: None,
            state: None,
        }
    }
}

impl Step {
    pub(crate) fn new(kind: Kind, name: &str, now: Time) -> Self {
        Self {
            id: Uuid::now_v7().to_string(),
            name: name.into(),
            kind,
            status: Status::Running,
            parent_id: String::new(),
            group_id: String::new(),
            payload: None,
            attempts: vec![Attempt::new(now)],
            result: None,
            error: String::new(),
            wake_at: None,
            ordinal: 0,
            parent: 0,
            group: String::new(),
            retries: 0,
            gate: false,
        }
    }

    pub fn latest(&self) -> &Attempt {
        self.attempts.last().expect("validated attempt")
    }

    pub(crate) fn current(&mut self) -> &mut Attempt {
        self.attempts.last_mut().expect("validated attempt")
    }

    pub(crate) fn finish(&mut self, now: Time, output: Json) {
        self.status = Status::Succeeded;
        self.wake_at = None;
        self.result = Some(output.clone());
        let a = self.current();
        a.output = Some(output);
        a.ended_at = Some(now);
        a.state = None;
    }

    pub(crate) fn fail(&mut self, now: Time, error: &str) {
        self.wake_at = None;
        let a = self.current();
        a.error = error.into();
        a.ended_at = Some(now);
        a.state = None;
        tracing::warn!(step_id=self.id,attempt_id=self.latest().id,kind=?self.kind,"sandflow_attempt_failed");
        if self.attempts.len() <= usize::from(self.retries) {
            self.attempts.push(Attempt::new(now));
            self.status = Status::Running;
            self.error.clear();
        } else {
            self.status = Status::Paused;
            self.error = error.into();
        }
    }
}
