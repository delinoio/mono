// SPDX-License-Identifier: Apache-2.0

//! The background task that keeps this device connected to the relay.

use std::time::{Duration, Instant};

use tokio::time::sleep;

use super::{Relay, RelayConnection, RelayError, Session, Timing};
use crate::{
    error::{CommandError, ErrorCode},
    operation::{Operation, log_result},
};

/// How often a second app process looks if the first one ended.
const LOCK_RETRY: Duration = Duration::from_secs(60);
/// How often a mobile app that runs for a long time contacts the relay.
const MOBILE_INTERVAL: Duration = Duration::from_secs(24 * 60 * 60);

/// Delays that grow after each failure.
struct Backoff {
    timing: Timing,
    delay: Duration,
}

impl Backoff {
    fn new(timing: Timing) -> Self {
        Self {
            timing,
            delay: timing.min_delay,
        }
    }

    fn reset(&mut self) {
        self.delay = self.timing.min_delay;
    }

    /// Returns the next delay. The random part keeps the devices from
    /// connecting at the same time after the relay restarted.
    fn next(&mut self) -> Duration {
        let mut random = [0];
        // Without randomness, the delay only has no random part.
        let _ = getrandom::fill(&mut random);
        let half = self.delay / 2;
        let delay = half + half * u32::from(random[0]) / 255;
        self.delay = (self.delay * 2).min(self.timing.max_delay);
        delay
    }
}

/// Why a connection ended without a failure.
enum End {
    /// The device has no subscription.
    Idle,
    /// Another process of the app has the stream.
    OtherProcess,
    /// The relay ends every stream after some minutes.
    Closed,
}

impl Relay {
    /// Runs until the app ends.
    pub async fn run(self) {
        let mut backoff = Backoff::new(self.0.timing);
        loop {
            let started = Instant::now();
            let end = if self.0.platform.has_stream() {
                self.watch().await
            } else {
                // Pushes need no connection, only a registered device.
                // A failed endpoint needs another attempt soon.
                self.sync().await.and_then(|session| {
                    session
                        .and_then(|session| session.failure)
                        .map_or(Ok(End::Idle), Err)
                })
            };
            if started.elapsed() >= self.0.timing.stable {
                backoff.reset();
            }
            let delay = match end {
                Ok(End::Idle) => {
                    self.set_connection(RelayConnection::Idle, None);
                    backoff.reset();
                    MOBILE_INTERVAL
                }
                Ok(End::OtherProcess) => {
                    self.set_connection(RelayConnection::Idle, None);
                    LOCK_RETRY
                }
                Ok(End::Closed) => {
                    self.set_connection(RelayConnection::Connecting, None);
                    backoff.next()
                }
                Err(error) => {
                    self.set_connection(RelayConnection::Failed, Some(error));
                    backoff.next()
                }
            };
            tokio::select! {
                () = sleep(delay) => {}
                () = self.0.changed.notified() => {}
            }
        }
    }

    /// Opens one stream and handles its messages until it ends.
    async fn watch(&self) -> Result<End, CommandError> {
        // The next stream tries the failed endpoints again.
        let Some(session) = self.sync().await? else {
            return Ok(End::Idle);
        };
        let relay = self.clone();
        let lock = self
            .0
            .core
            .blocking(move |_| Ok(relay.lock_stream()))
            .await?;
        let Some(_lock) = lock else {
            return Ok(End::OtherProcess);
        };

        let started = Instant::now();
        let result = self.handle_stream(&session).await;
        log_result(Operation::RelayWatch, None, None, started, &result);
        result
    }

    async fn handle_stream(&self, session: &Session) -> Result<End, CommandError> {
        let device_id = session.device.device_id;
        let credential = &session.device.credential;
        self.set_connection(RelayConnection::Connecting, None);
        let mut stream = match session.client.watch(credential, self.0.timing.idle).await {
            Ok(stream) => stream,
            Err(error) => return Err(self.stream_error(session, error).await),
        };
        loop {
            tokio::select! {
                message = stream.next() => match message {
                    Ok(Some(message)) => {
                        // The relay sends a keepalive when the stream starts.
                        self.set_connection(RelayConnection::Connected, None);
                        if let Some(check) = self.receive(message).await {
                            let relay = self.clone();
                            tauri::async_runtime::spawn(async move {
                                relay.check_all(check).await;
                            });
                        }
                    }
                    Ok(None) => return Ok(End::Closed),
                    Err(error) => return Err(self.stream_error(session, error).await),
                },
                () = self.0.changed.notified() => match self.sync().await {
                    Ok(None) => return Ok(End::Idle),
                    Ok(Some(new)) if new.device.device_id != device_id => {
                        return Ok(End::Closed);
                    }
                    Ok(Some(_)) => {}
                    // The stream shows if the relay is reachable. The next
                    // connection tries the change again.
                    Err(error) if error.code == ErrorCode::RelayUnreachable => return Err(error),
                    Err(_) => {}
                },
            }
        }
    }

    async fn stream_error(&self, session: &Session, error: RelayError) -> CommandError {
        if error == RelayError::Unauthenticated
            && let Err(error) = self.forget_device(session.device.device_id).await
        {
            return error;
        }
        error.into()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn delays_grow_to_a_limit() {
        let timing = Timing {
            min_delay: Duration::from_secs(1),
            max_delay: Duration::from_secs(5),
            ..Timing::default()
        };
        let mut backoff = Backoff::new(timing);

        for expected in [1, 2, 4, 5, 5] {
            let delay = backoff.next();
            let expected = Duration::from_secs(expected);
            assert!(delay >= expected / 2 && delay <= expected, "{delay:?}");
        }
        backoff.reset();
        assert!(backoff.next() <= Duration::from_secs(1));
    }
}
