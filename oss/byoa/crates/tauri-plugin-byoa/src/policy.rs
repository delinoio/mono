// SPDX-License-Identifier: Apache-2.0

use std::{ffi::OsString, path::PathBuf};

/// An agent that is off by default.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
#[non_exhaustive]
pub enum Agent {
    /// Claude Code. Read the terms of Anthropic before you turn it on.
    ClaudeCode,
}

impl Agent {
    fn name(self) -> &'static str {
        match self {
            Agent::ClaudeCode => "claude-code",
        }
    }
}

/// What the application permits. The default permits no run.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Policy {
    directories: Vec<PathBuf>,
    auto_approve: bool,
    agents: Vec<Agent>,
}

impl Policy {
    /// Permits runs in the directory tree. The directory must exist when a
    /// window connects.
    pub fn allow_dir(mut self, path: impl Into<PathBuf>) -> Self {
        self.directories.push(path.into());
        self
    }

    /// Permits runs in which the agent acts without a question to the user.
    pub fn allow_auto_approve(mut self) -> Self {
        self.auto_approve = true;
        self
    }

    /// Turns on an agent that is off by default.
    pub fn enable_agent(mut self, agent: Agent) -> Self {
        self.agents.push(agent);
        self
    }

    /// The command line of `byoa`.
    pub(crate) fn arguments(&self) -> Vec<OsString> {
        let mut arguments: Vec<OsString> = vec!["serve".into(), "--stdio".into()];
        for path in &self.directories {
            arguments.push("--allow-dir".into());
            arguments.push(path.into());
        }
        if self.auto_approve {
            arguments.push("--allow-auto-approve".into());
        }
        for agent in &self.agents {
            arguments.push("--enable-agent".into());
            arguments.push(agent.name().into());
        }
        arguments
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_default_permits_nothing() {
        assert_eq!(Policy::default().arguments(), ["serve", "--stdio"]);
    }

    #[test]
    fn arguments_hold_the_policy() {
        let policy = Policy::default()
            .allow_dir("/a b")
            .allow_dir("--allow-auto-approve")
            .allow_auto_approve()
            .enable_agent(Agent::ClaudeCode);
        assert_eq!(
            policy.arguments(),
            [
                "serve",
                "--stdio",
                "--allow-dir",
                "/a b",
                "--allow-dir",
                "--allow-auto-approve",
                "--allow-auto-approve",
                "--enable-agent",
                "claude-code"
            ]
        );
    }
}
