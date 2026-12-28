// SPDX-License-Identifier: Apache-2.0
//! Local Logto sessions for the native clients. Callers hold their session
//! mutex across refresh requests, token rotation and storage updates.

use std::time::{Duration, Instant, SystemTime};

use uuid::Uuid;
use zeroize::Zeroizing;

#[cfg(target_os = "android")]
mod android;
#[cfg(target_os = "ios")]
mod ios;

pub mod login;

type Secret = Zeroizing<String>;

#[derive(Debug)]
pub struct StorageError;

trait Store: Send + Sync {
    fn load(&self) -> Result<Option<Secret>, StorageError>;
    fn save(&self, refresh: &str) -> Result<(), StorageError>;
    fn clear(&self) -> Result<(), StorageError>;
}

#[cfg(any(target_os = "ios", target_os = "android"))]
struct DeviceStore {
    app: &'static str,
    account: String,
}

/// Access tokens, the local handle and account-specific state are never saved.
pub struct Session<T> {
    id: Uuid,
    refresh: Secret,
    pub data: T,
}

impl<T> Session<T> {
    pub fn refresh(&self) -> &str {
        &self.refresh
    }
}

#[derive(PartialEq, Eq)]
enum Persistence {
    Unread,
    Synced,
    Pending,
}

pub struct Sessions<T> {
    store: Option<Box<dyn Store>>,
    current: Option<Session<T>>,
    persistence: Persistence,
}

impl<T: Default> Sessions<T> {
    pub fn new(app: &'static str, registration: Option<(&str, &str)>) -> Self {
        #[cfg(any(target_os = "ios", target_os = "android"))]
        let store = registration.map(|(tenant, client)| {
            Box::new(DeviceStore {
                app,
                account: format!("{tenant}|{client}"),
            }) as Box<dyn Store>
        });
        #[cfg(not(any(target_os = "ios", target_os = "android")))]
        let store = {
            let _ = (app, registration);
            None
        };
        Self {
            store,
            current: None,
            persistence: Persistence::Unread,
        }
    }

    /// The first status request restores the local grant without needing a
    /// network connection. A locked device can retry the read later.
    pub fn status(&mut self) -> Result<Option<Uuid>, StorageError> {
        if self.persistence == Persistence::Unread {
            if let Some(store) = &self.store
                && let Some(refresh) = store
                    .load()
                    .inspect_err(|_| tracing::warn!("session_read_failed"))?
                && !refresh.is_empty()
            {
                self.current = Some(Session {
                    id: Uuid::now_v7(),
                    refresh,
                    data: T::default(),
                });
            }
            self.persistence = Persistence::Synced;
        }
        self.flush()?;
        Ok(self.current.as_ref().map(|s| s.id))
    }

    pub fn get(&mut self, id: Uuid) -> Option<&mut Session<T>> {
        self.current.as_mut().filter(|s| s.id == id)
    }

    pub fn start(&mut self, id: Uuid, refresh: Secret) -> Result<(), StorageError> {
        if let Some(store) = &self.store {
            store
                .save(&refresh)
                .inspect_err(|_| tracing::warn!("session_save_failed"))?;
        }
        self.current = Some(Session {
            id,
            refresh,
            data: T::default(),
        });
        self.persistence = Persistence::Synced;
        Ok(())
    }

    /// A rotated token can invalidate its predecessor even if the device
    /// becomes locked during the request. Retain the new grant for retries.
    pub fn rotate(&mut self, refresh: Option<Secret>) -> Result<(), StorageError> {
        if let (Some(current), Some(refresh)) = (&mut self.current, refresh) {
            current.refresh = refresh;
            self.persistence = Persistence::Pending;
        }
        self.flush()
    }

    pub fn clear(&mut self) -> Result<(), StorageError> {
        self.current = None;
        self.persistence = Persistence::Pending;
        self.flush()
    }

    pub fn expire(&mut self, id: Uuid) {
        if self.get(id).is_some() {
            // Always reject this handle. Retry failed deletion on status.
            let _ = self.clear();
        }
    }

    fn flush(&mut self) -> Result<(), StorageError> {
        if self.persistence == Persistence::Pending {
            if let Some(store) = &self.store {
                match &self.current {
                    Some(session) => store.save(session.refresh()),
                    None => store.clear(),
                }
                .inspect_err(|_| {
                    tracing::warn!(clearing = self.current.is_none(), "session_write_failed")
                })?;
            }
            self.persistence = Persistence::Synced;
        }
        Ok(())
    }
}

/// A monotonic clock may pause during device sleep. Also check wall time
/// so that waking the phone does not send a stale token and trigger a 401.
pub struct TokenLifetime {
    monotonic: Instant,
    wall: SystemTime,
}

impl TokenLifetime {
    pub fn start() -> Self {
        Self {
            monotonic: Instant::now(),
            wall: SystemTime::now(),
        }
    }

    pub fn with_lifetime(self, seconds: u64) -> Self {
        let ttl = Duration::from_secs(seconds.min(86400).saturating_sub(30));
        Self {
            monotonic: self.monotonic + ttl,
            wall: self.wall + ttl,
        }
    }

    pub fn valid(&self) -> bool {
        self.monotonic > Instant::now() && self.wall > SystemTime::now()
    }
}

#[cfg(test)]
mod tests {
    use std::sync::{Arc, Mutex};

    use super::*;

    #[derive(Default, Clone)]
    struct Device(Arc<Mutex<Option<Secret>>>);

    impl Device {
        fn launch(&self) -> Sessions<Vec<u8>> {
            Sessions {
                store: Some(Box::new(self.clone())),
                current: None,
                persistence: Persistence::Unread,
            }
        }
    }

    impl Store for Device {
        fn load(&self) -> Result<Option<Secret>, StorageError> {
            Ok(self.0.try_lock().map_err(|_| StorageError)?.clone())
        }

        fn save(&self, refresh: &str) -> Result<(), StorageError> {
            *self.0.try_lock().map_err(|_| StorageError)? = Some(Secret::new(refresh.into()));
            Ok(())
        }

        fn clear(&self) -> Result<(), StorageError> {
            *self.0.try_lock().map_err(|_| StorageError)? = None;
            Ok(())
        }
    }

    #[test]
    fn restart_restores_only_the_latest_grant() {
        let device = Device::default();
        let mut first = device.launch();
        assert_eq!(first.status().unwrap(), None);
        let id = Uuid::now_v7();
        first.start(id, Secret::new("initial".into())).unwrap();
        first.get(id).unwrap().data.push(1);
        first.rotate(Some(Secret::new("latest".into()))).unwrap();
        first.rotate(None).unwrap();
        drop(first);

        let mut next = device.launch();
        let restored = next.status().unwrap().unwrap();
        assert_ne!(restored, id);
        assert_eq!(next.status().unwrap(), Some(restored));
        assert!(next.get(id).is_none());
        let session = next.get(restored).unwrap();
        assert_eq!(session.refresh(), "latest");
        assert!(session.data.is_empty());
        next.clear().unwrap();
        assert_eq!(device.launch().status().unwrap(), None);
    }

    #[test]
    fn a_late_rejection_cannot_remove_a_replacement_grant() {
        let device = Device::default();
        let mut sessions = device.launch();
        let old = Uuid::now_v7();
        sessions.start(old, Secret::new("old".into())).unwrap();
        let id = Uuid::now_v7();
        sessions.start(id, Secret::new("new".into())).unwrap();
        sessions.expire(old);
        assert_eq!(sessions.status().unwrap(), Some(id));
        assert_eq!(device.load().unwrap().unwrap().as_str(), "new");
        sessions.expire(id);
        assert_eq!(device.launch().status().unwrap(), None);
    }

    #[test]
    fn temporary_storage_failures_allow_retry_without_reviving_an_old_grant() {
        let device = Device::default();
        device.save("saved").unwrap();
        let mut sessions = device.launch();
        let locked = device.0.lock().unwrap();
        assert!(sessions.status().is_err());
        drop(locked);
        let id = sessions.status().unwrap().unwrap();
        let locked = device.0.lock().unwrap();
        assert!(
            sessions
                .rotate(Some(Secret::new("rotated".into())))
                .is_err()
        );
        assert_eq!(sessions.get(id).unwrap().refresh(), "rotated");
        drop(locked);
        sessions.rotate(None).unwrap();
        assert_eq!(device.load().unwrap().unwrap().as_str(), "rotated");
        let locked = device.0.lock().unwrap();
        assert!(sessions.clear().is_err());
        assert!(sessions.get(id).is_none());
        drop(locked);
        assert_eq!(sessions.status().unwrap(), None);
        assert_eq!(device.launch().status().unwrap(), None);
    }

    #[test]
    fn a_suspended_clock_does_not_extend_access() {
        let mut expiry = TokenLifetime::start().with_lifetime(300);
        assert!(expiry.valid());
        expiry.wall -= Duration::from_secs(3600);
        assert!(!expiry.valid());
        assert!(!TokenLifetime::start().with_lifetime(30).valid());
    }
}
