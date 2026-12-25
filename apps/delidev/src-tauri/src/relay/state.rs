// SPDX-License-Identifier: Apache-2.0

//! What the notifications remember on this device: the events that the app
//! already handled, the results of the last checks and the translated texts.
//!
//! The files contain no credential, so they are not part of the vault. They
//! are not in the cache directory either, because a check without the last
//! result cannot tell which problem is new.

use std::{
    collections::{BTreeMap, VecDeque},
    fs, io,
    path::PathBuf,
    sync::{Mutex, PoisonError},
};

use serde::{Deserialize, Serialize, de::DeserializeOwned};
use uuid::Uuid;

use crate::{
    error::{CommandError, Field},
    services::supabase::ProjectStatus,
    vault::{create_private_directory, write_private_file},
};

/// Far above the events that a relay can send again. By default, it sends at
/// most 120 events to a device in an hour.
const MAX_HANDLED: usize = 512;
const MAX_TEXT_CHARS: usize = 200;

const HANDLED_FILE: &str = "handled.json";
const TEXTS_FILE: &str = "texts.json";

/// Translated texts of the notifications that a check shows. The Rust shell has
/// no text of its own, and a check runs without the frontend.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NotificationTexts {
    pub sitemap_errors: String,
    pub sitemap_warnings: String,
    pub project_healthy: String,
    pub project_unhealthy: String,
    pub project_inactive: String,
    pub project_failed: String,
    pub project_removed: String,
}

impl NotificationTexts {
    pub fn validate(&self) -> Result<(), CommandError> {
        let texts = [
            &self.sitemap_errors,
            &self.sitemap_warnings,
            &self.project_healthy,
            &self.project_unhealthy,
            &self.project_inactive,
            &self.project_failed,
            &self.project_removed,
        ];
        let usable = |text: &&String| {
            !text.trim().is_empty()
                && text.chars().count() <= MAX_TEXT_CHARS
                && !text.chars().any(char::is_control)
        };
        if texts.iter().all(usable) {
            Ok(())
        } else {
            Err(CommandError::invalid(Field::Texts))
        }
    }
}

/// Problems of a sitemap.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct SitemapCounts {
    pub errors: u64,
    pub warnings: u64,
}

/// The result of the last check of a connection.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Baseline {
    /// Sites with their sitemaps.
    pub sites: BTreeMap<String, BTreeMap<String, SitemapCounts>>,
    /// Projects with their last status that was not a transition.
    pub projects: BTreeMap<String, ProjectStatus>,
}

/// The part of a baseline that a problem replaced.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Previous {
    SitemapErrors {
        site: String,
        url: String,
        count: u64,
    },
    SitemapWarnings {
        site: String,
        url: String,
        count: u64,
    },
    Project {
        id: String,
        status: ProjectStatus,
    },
}

impl Baseline {
    /// Makes the next check find a problem again.
    pub fn restore(&mut self, previous: Previous) {
        match previous {
            Previous::SitemapErrors { site, url, count } => {
                self.sitemap(site, url).errors = count;
            }
            Previous::SitemapWarnings { site, url, count } => {
                self.sitemap(site, url).warnings = count;
            }
            Previous::Project { id, status } => {
                self.projects.insert(id, status);
            }
        }
    }

    fn sitemap(&mut self, site: String, url: String) -> &mut SitemapCounts {
        self.sites.entry(site).or_default().entry(url).or_default()
    }
}

pub struct StateStore {
    directory: PathBuf,
    /// Serializes the changes of the handled events.
    gate: Mutex<()>,
}

impl StateStore {
    pub fn new(directory: PathBuf) -> Self {
        Self {
            directory,
            gate: Mutex::new(()),
        }
    }

    /// Returns `None` also for a file that this app version cannot read.
    fn load<T: DeserializeOwned>(&self, name: &str) -> Option<T> {
        serde_json::from_slice(&fs::read(self.directory.join(name)).ok()?).ok()
    }

    fn store<T: Serialize>(&self, name: &str, value: &T) -> io::Result<()> {
        create_private_directory(&self.directory)?;
        let temporary = self.directory.join(format!("{}.tmp", Uuid::now_v7()));
        let written =
            write_private_file(&temporary, &serde_json::to_vec(value)?).and_then(|file| {
                // Windows does not rename an open file.
                drop(file);
                fs::rename(&temporary, self.directory.join(name))
            });
        if written.is_err() {
            let _ = fs::remove_file(&temporary);
        }
        written
    }

    fn change_handled(&self, change: impl FnOnce(&mut VecDeque<Uuid>) -> bool) -> bool {
        let _guard = self.gate.lock().unwrap_or_else(PoisonError::into_inner);
        let mut handled: VecDeque<Uuid> = self.load(HANDLED_FILE).unwrap_or_default();
        let changed = change(&mut handled);
        if changed {
            handled.drain(..handled.len().saturating_sub(MAX_HANDLED));
            // Without the file, the app can only show an event two times.
            let _ = self.store(HANDLED_FILE, &handled);
        }
        changed
    }

    /// Marks a message as handled. Returns `false` when it was handled before.
    pub fn claim(&self, id: Uuid) -> bool {
        self.change_handled(|handled| {
            let new = !handled.contains(&id);
            if new {
                handled.push_back(id);
            }
            new
        })
    }

    /// Lets the app handle a message again, because it failed.
    pub fn release(&self, id: Uuid) {
        self.change_handled(|handled| {
            let before = handled.len();
            handled.retain(|other| *other != id);
            handled.len() != before
        });
    }

    fn baseline_file(connection_id: Uuid) -> String {
        format!("check-{connection_id}.json")
    }

    /// Returns `None` before the first check of the connection.
    pub fn baseline(&self, connection_id: Uuid) -> Option<Baseline> {
        self.load(&Self::baseline_file(connection_id))
    }

    pub fn set_baseline(&self, connection_id: Uuid, baseline: &Baseline) -> io::Result<()> {
        self.store(&Self::baseline_file(connection_id), baseline)
    }

    /// Deletes the results of the connections that `keep` does not name.
    pub fn retain_baselines(&self, keep: &[Uuid]) {
        let Ok(entries) = fs::read_dir(&self.directory) else {
            return;
        };
        for entry in entries.flatten() {
            let name = entry.file_name();
            let connection_id = name
                .to_str()
                .and_then(|name| name.strip_prefix("check-")?.strip_suffix(".json"))
                .and_then(|id| Uuid::parse_str(id).ok());
            if connection_id.is_some_and(|id| !keep.contains(&id)) {
                let _ = fs::remove_file(entry.path());
            }
        }
    }

    pub fn texts(&self) -> Option<NotificationTexts> {
        self.load(TEXTS_FILE)
    }

    pub fn set_texts(&self, texts: &NotificationTexts) -> io::Result<()> {
        if self.texts().as_ref() == Some(texts) {
            return Ok(());
        }
        self.store(TEXTS_FILE, texts)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{relay::testing::texts, vault::testing::TestDirectory};

    #[test]
    fn a_message_is_handled_one_time_also_after_a_restart() {
        let directory = TestDirectory::new();
        let store = StateStore::new(directory.0.clone());
        let first = Uuid::now_v7();

        assert!(store.claim(first));
        assert!(!store.claim(first));
        assert!(!StateStore::new(directory.0.clone()).claim(first));
        store.release(first);
        assert!(store.claim(first));

        for _ in 0..MAX_HANDLED {
            assert!(store.claim(Uuid::now_v7()));
        }
        let handled: Vec<Uuid> = store.load(HANDLED_FILE).unwrap();
        assert_eq!(handled.len(), MAX_HANDLED);
        assert!(!handled.contains(&first));
    }

    #[test]
    fn keeps_the_last_check_of_the_named_connections() {
        let directory = TestDirectory::new();
        let store = StateStore::new(directory.0.join("state"));
        let (one, two) = (Uuid::now_v7(), Uuid::now_v7());
        store.retain_baselines(&[]);
        assert_eq!(store.baseline(one), None);

        let baseline = Baseline {
            projects: BTreeMap::from([("ref".to_owned(), ProjectStatus::Healthy)]),
            ..Baseline::default()
        };
        store.set_baseline(one, &baseline).unwrap();
        store.set_baseline(two, &baseline).unwrap();
        store.set_texts(&texts()).unwrap();
        store.retain_baselines(&[two]);

        assert_eq!(store.baseline(one), None);
        assert_eq!(store.baseline(two), Some(baseline));
        assert_eq!(store.texts(), Some(texts()));
    }

    #[test]
    fn rejects_unusable_texts() {
        assert_eq!(texts().validate(), Ok(()));
        for text in ["", " ", "a\nb", &"x".repeat(MAX_TEXT_CHARS + 1)] {
            let texts = NotificationTexts {
                project_failed: text.to_owned(),
                ..texts()
            };
            assert_eq!(texts.validate(), Err(CommandError::invalid(Field::Texts)));
        }
    }
}
