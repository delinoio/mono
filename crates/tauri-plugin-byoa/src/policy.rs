// SPDX-License-Identifier: Apache-2.0

use std::{
    ffi::OsString,
    path::{Path, PathBuf},
};

/// An agent whose executable the user can select.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Agent {
    Codex,
    ClaudeCode,
    Grok,
    Antigravity,
    OpenCode,
}

impl Agent {
    /// The name in the arguments of `byoa`.
    fn name(self) -> &'static str {
        match self {
            Agent::Codex => "codex",
            Agent::ClaudeCode => "claude-code",
            Agent::Grok => "grok",
            Agent::Antigravity => "antigravity",
            Agent::OpenCode => "opencode",
        }
    }
}

/// What a connection may do. Only the Rust code of the application sets it,
/// because the web content is less trusted. The policy becomes the arguments
/// of `byoa`, which enforces it for every run.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Policy {
    pub(crate) command: Option<PathBuf>,
    directories: Vec<PathBuf>,
    auto_approve: bool,
    codex_persistent_rules: bool,
    agents: Vec<(Agent, PathBuf)>,
}

impl Policy {
    /// A policy that permits no run. The user can still see the agents and log
    /// in.
    pub fn new() -> Self {
        Self::default()
    }

    /// Uses this `byoa` executable and searches no other.
    #[must_use]
    pub fn command_path(mut self, path: impl Into<PathBuf>) -> Self {
        self.command = Some(path.into());
        self
    }

    /// Permits runs in this directory and its subdirectories. The directory
    /// must exist when a connection opens. It is not a sandbox.
    #[must_use]
    pub fn allow_directory(mut self, path: impl Into<PathBuf>) -> Self {
        self.directories.push(path.into());
        self
    }

    /// Permits runs that act without asking the user.
    #[must_use]
    pub fn allow_auto_approve(mut self) -> Self {
        self.auto_approve = true;
        self
    }

    /// Offers interactive approvals that save command prefixes in the user's
    /// Codex rules for all sessions and projects. Requires a `byoa` executable
    /// that supports `--allow-codex-persistent-rules`.
    #[must_use]
    pub fn allow_codex_persistent_rules(mut self) -> Self {
        self.codex_persistent_rules = true;
        self
    }

    /// Uses this executable for an agent and searches no other.
    #[must_use]
    pub fn agent_path(mut self, agent: Agent, path: impl AsRef<Path>) -> Self {
        self.agents.push((agent, path.as_ref().to_path_buf()));
        self
    }

    pub(crate) fn arguments(&self) -> Vec<OsString> {
        // Legacy executables reject either flag before serving a request.
        // Keep the deny flag even though compatible executables deny by
        // default.
        let codex_rules = if self.codex_persistent_rules {
            "--allow-codex-persistent-rules"
        } else {
            "--deny-codex-persistent-rules"
        };
        let mut arguments: Vec<OsString> =
            vec!["serve".into(), "--stdio".into(), codex_rules.into()];
        for directory in &self.directories {
            arguments.push("--allow-dir".into());
            arguments.push(directory.into());
        }
        if self.auto_approve {
            arguments.push("--allow-auto-approve".into());
        }
        for (agent, path) in &self.agents {
            let mut value = OsString::from(agent.name());
            value.push("=");
            value.push(path);
            arguments.push("--agent-path".into());
            arguments.push(value);
        }
        arguments
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn arguments_hold_the_policy() {
        assert_eq!(
            Policy::new().arguments(),
            ["serve", "--stdio", "--deny-codex-persistent-rules"]
        );
        let policy = Policy::new()
            .allow_directory("/work")
            .allow_directory("/other dir")
            .allow_auto_approve()
            .agent_path(Agent::ClaudeCode, "/bin/claude");
        assert_eq!(
            policy.arguments(),
            [
                "serve",
                "--stdio",
                "--deny-codex-persistent-rules",
                "--allow-dir",
                "/work",
                "--allow-dir",
                "/other dir",
                "--allow-auto-approve",
                "--agent-path",
                "claude-code=/bin/claude",
            ]
        );
    }

    #[test]
    fn persistent_codex_rules_require_an_opt_in() {
        assert_eq!(
            Policy::new().allow_codex_persistent_rules().arguments(),
            ["serve", "--stdio", "--allow-codex-persistent-rules"]
        );
    }
}
