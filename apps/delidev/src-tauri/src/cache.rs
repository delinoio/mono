// SPDX-License-Identifier: Apache-2.0

//! The last successful data of each connection.
//!
//! Every connection has one directory, so that deleting a connection deletes
//! its data. The files are not part of settings sync.

use std::{
    fs, io,
    path::{Path, PathBuf},
};

use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::Value;
use sha2::{Digest, Sha256};
use uuid::Uuid;

use crate::vault::{create_private_directory, write_private_file};

/// Files that one connection keeps. A write deletes the oldest ones.
const MAX_ENTRIES: usize = 64;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Cached<T> {
    pub data: T,
    pub fetched_at_ms: u64,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Entry<T> {
    /// The complete key, so that a hash collision is not a match.
    key: Value,
    fetched_at_ms: u64,
    data: T,
}

#[derive(Debug, Clone)]
pub struct Cache {
    root: PathBuf,
}

impl Cache {
    pub fn new(root: PathBuf) -> Self {
        Self { root }
    }

    fn directory(&self, connection_id: Uuid) -> PathBuf {
        self.root.join(connection_id.to_string())
    }

    fn file(&self, connection_id: Uuid, key: &Value) -> PathBuf {
        let digest = Sha256::digest(key.to_string());
        let name: String = digest[..16]
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect();
        self.directory(connection_id).join(format!("{name}.json"))
    }

    pub fn store<T: Serialize>(
        &self,
        connection_id: Uuid,
        key: &Value,
        data: &T,
        fetched_at_ms: u64,
    ) -> io::Result<()> {
        let entry = Entry {
            key: key.clone(),
            fetched_at_ms,
            data,
        };
        let directory = self.directory(connection_id);
        let target = self.file(connection_id, key);
        create_private_directory(&directory)?;
        // Concurrent requests with the same key must not share this file.
        let temporary = directory.join(format!("{}.tmp", Uuid::now_v7()));
        let written =
            write_private_file(&temporary, &serde_json::to_vec(&entry)?).and_then(|file| {
                // Windows does not rename an open file.
                drop(file);
                fs::rename(&temporary, &target)
            });
        if written.is_err() {
            let _ = fs::remove_file(&temporary);
        }
        written?;
        remove_oldest(&directory, &target)
    }

    /// Returns `None` also for data that this app version cannot read.
    pub fn load<T: DeserializeOwned>(&self, connection_id: Uuid, key: &Value) -> Option<Cached<T>> {
        let bytes = fs::read(self.file(connection_id, key)).ok()?;
        let entry: Entry<T> = serde_json::from_slice(&bytes).ok()?;
        (entry.key == *key).then_some(Cached {
            data: entry.data,
            fetched_at_ms: entry.fetched_at_ms,
        })
    }

    /// Removes the data of one key, and the directory when it is empty then.
    pub fn remove(&self, connection_id: Uuid, key: &Value) {
        let _ = fs::remove_file(self.file(connection_id, key));
        let _ = fs::remove_dir(self.directory(connection_id));
    }

    pub fn remove_connection(&self, connection_id: Uuid) -> io::Result<()> {
        remove_directory(&self.directory(connection_id))
    }

    pub fn remove_all(&self) -> io::Result<()> {
        remove_directory(&self.root)
    }
}

fn remove_directory(path: &Path) -> io::Result<()> {
    match fs::remove_dir_all(path) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => Err(error),
        _ => Ok(()),
    }
}

/// `newest` always stays, because files can have equal modification times.
fn remove_oldest(directory: &Path, newest: &Path) -> io::Result<()> {
    let mut files = Vec::new();
    for entry in fs::read_dir(directory)? {
        let entry = entry?;
        if entry.path() == newest {
            continue;
        }
        // Another request can delete the file at the same time.
        if let Ok(modified) = entry.metadata().and_then(|metadata| metadata.modified()) {
            files.push((modified, entry.path()));
        }
    }
    files.sort();
    let excess = (files.len() + 1).saturating_sub(MAX_ENTRIES);
    for (_, path) in &files[..excess] {
        let _ = fs::remove_file(path);
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;
    use crate::vault::testing::TestDirectory;

    #[test]
    fn keeps_the_data_of_each_key_and_connection() {
        let directory = TestDirectory::new();
        let cache = Cache::new(directory.0.join("cache"));
        let (one, two) = (Uuid::now_v7(), Uuid::now_v7());

        cache.store(one, &json!(["a"]), &1, 10).unwrap();
        cache.store(one, &json!(["b"]), &2, 20).unwrap();
        cache.store(two, &json!(["a"]), &3, 30).unwrap();
        cache.store(one, &json!(["a"]), &4, 40).unwrap();

        let load = |id, key: Value| cache.load::<u8>(id, &key).map(|item| item.data);
        assert_eq!(
            cache.load(one, &json!(["a"])),
            Some(Cached {
                data: 4,
                fetched_at_ms: 40
            })
        );
        assert_eq!(load(one, json!(["b"])), Some(2));
        assert_eq!(load(one, json!(["c"])), None);

        cache.remove(one, &json!(["b"]));
        assert_eq!(load(one, json!(["b"])), None);
        assert_eq!(load(one, json!(["a"])), Some(4));

        cache.remove_connection(one).unwrap();
        cache.remove_connection(one).unwrap();
        assert_eq!(load(one, json!(["a"])), None);
        assert_eq!(load(two, json!(["a"])), Some(3));
        cache.remove_all().unwrap();
        assert_eq!(load(two, json!(["a"])), None);
    }

    #[test]
    fn ignores_unreadable_data() {
        let directory = TestDirectory::new();
        let cache = Cache::new(directory.0.clone());
        let (id, key) = (Uuid::now_v7(), json!(["a"]));
        cache.store(id, &key, &"text", 10).unwrap();

        assert_eq!(cache.load::<u8>(id, &key), None);
        fs::write(cache.file(id, &key), b"{").unwrap();
        assert_eq!(cache.load::<String>(id, &key), None);
    }

    #[test]
    fn limits_the_number_of_files() {
        let directory = TestDirectory::new();
        let cache = Cache::new(directory.0.clone());
        let id = Uuid::now_v7();

        for index in 0..MAX_ENTRIES + 5 {
            cache.store(id, &json!(index), &index, 10).unwrap();
        }

        let count = fs::read_dir(cache.directory(id)).unwrap().count();
        assert_eq!(count, MAX_ENTRIES);
        assert!(cache.load::<usize>(id, &json!(MAX_ENTRIES + 4)).is_some());
    }
}
