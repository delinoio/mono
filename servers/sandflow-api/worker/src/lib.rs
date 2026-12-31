// SPDX-License-Identifier: FSL-1.1-ALv2

//! One durable SandFlow turn. The caller persists the run between turns.
mod decision;
pub mod payload;
pub mod replay;
pub mod rustls_provider;
mod state;
use chrono::Duration;
pub use state::*;

#[derive(Default)]
pub struct Response {
    pub pending: bool,
    pub session_id: String,
    pub device_id: String,
    pub state: Option<Json>,
    pub output: Option<Json>,
    pub error: String,
}

impl Response {
    pub fn failed(error: &str) -> Self {
        Self {
            error: error.into(),
            ..Self::default()
        }
    }
}

impl Run {
    pub fn new(workflow_id: String, definition: Definition, memory: String, now: Time) -> Self {
        let mut r = Self {
            id: uuid::Uuid::now_v7().to_string(),
            workflow_id,
            definition,
            input: encode(()),
            memory,
            status: Status::Running,
            steps: vec![],
            created_at: now,
            updated_at: now,
            wake_at: None,
            output: None,
            error: String::new(),
            manager_session_id: String::new(),
            manager_state: None,
        };
        r.controller(now);
        r
    }

    fn controller(&mut self, now: Time) {
        self.steps.push(match self.definition.mode {
            Mode::Goal => Step::new(Kind::Manager, "Plan next steps", now),
            Mode::Typescript => Step::new(Kind::Script, "Run TypeScript", now),
        });
    }

    pub fn schedule(&mut self, now: Time) {
        self.updated_at = now;
        self.wake_at = None;
        self.error.clear();
        if matches!(self.status, Status::Succeeded | Status::Cancelled) {
            return;
        }
        let mut ready = false;
        let mut waiting = false;
        for s in &self.steps {
            match s.status {
                Status::Paused => {
                    self.status = Status::Paused;
                    self.error.clone_from(&s.error);
                    self.wake_at = None;
                    return;
                }
                Status::Running => ready = true,
                Status::Waiting => {
                    waiting = true;
                    if let Some(t) = s.wake_at {
                        self.wake_at = Some(self.wake_at.map_or(t, |old| old.min(t)));
                    }
                }
                _ => {}
            }
        }
        if ready || !waiting {
            self.status = Status::Running;
            self.wake_at = None;
        } else {
            self.status = Status::Waiting;
        }
    }

    // A newly created attempt must cross the storage boundary before dispatch.
    pub fn prepare(&mut self, now: Time) -> Result<Vec<usize>, &'static str> {
        if self.status != Status::Running
            && !(self.status == Status::Waiting && self.wake_at.is_some_and(|t| t <= now))
        {
            return Ok(vec![]);
        }
        if self.steps.is_empty() || self.steps.iter().any(|s| s.attempts.is_empty()) {
            return Err("invalid run history");
        }
        let mut due = vec![];
        for (i, s) in self.steps.iter_mut().enumerate() {
            if s.status == Status::Running {
                due.push(i);
            } else if s.status == Status::Waiting && s.wake_at.is_some_and(|t| t <= now) {
                if s.kind == Kind::Sleep {
                    s.finish(now, encode(()));
                } else {
                    due.push(i);
                }
            }
        }
        if due.is_empty() {
            self.schedule(now);
            if self.status == Status::Running {
                if self
                    .steps
                    .last()
                    .is_some_and(|s| s.gate && s.result.as_ref().is_some_and(|v| v.get() == "true"))
                {
                    self.approved(now)?;
                    self.schedule(now);
                } else {
                    self.controller(now);
                }
            }
        }
        // New submissions precede polls. Oldest poll deadlines go first.
        due.sort_by_key(|&i| self.steps[i].wake_at);
        due.truncate(8);
        Ok(due)
    }

    pub fn consume(&mut self, index: usize, mut response: Response, now: Time) {
        let step = &mut self.steps[index];
        let a = step.current();
        if !response.session_id.is_empty() {
            a.session_id = response.session_id;
        }
        if !response.device_id.is_empty() {
            a.device_id = response.device_id;
        }
        if response
            .state
            .as_ref()
            .is_some_and(|v| v.get().len() > 5 << 20)
        {
            response = Response::failed("The executor returned invalid state or output.");
        }
        if response.error.is_empty() && response.pending {
            a.state = response.state;
            step.status = Status::Waiting;
            step.wake_at = Some(now + Duration::seconds(2));
            return;
        }
        a.output = response.output.clone();
        if !response.error.is_empty() {
            step.fail(now, &response.error);
        } else if matches!(step.kind, Kind::Manager | Kind::Script) {
            if let Err(error) = self.decision(index, response.output, response.state, now) {
                self.steps[index].fail(now, error);
            }
        } else if let Some(output) = response.output {
            step.finish(now, output);
        } else {
            step.fail(now, "The executor returned no result.");
        }
    }
}

#[cfg(test)]
mod tests;
