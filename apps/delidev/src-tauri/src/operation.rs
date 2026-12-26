// SPDX-License-Identifier: Apache-2.0
use std::time::Instant;

use crate::error::CommandError;

#[derive(Debug)]
pub enum Operation {
    TelemetrySend,
}

pub fn log_result<T>(operation: Operation, started: Instant, result: &Result<T, CommandError>) {
    let duration_ms = started.elapsed().as_millis() as u64;
    match result {
        Ok(_) => tracing::info!(?operation, duration_ms, "finished"),
        Err(error) => tracing::warn!(?operation, duration_ms, failure=?error.code, "failed"),
    }
}

#[cfg(test)]
pub mod testing {
    use std::{
        io,
        sync::{Arc, Mutex},
    };

    #[derive(Clone, Default)]
    struct Captured(Arc<Mutex<Vec<u8>>>);

    impl io::Write for Captured {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0.lock().unwrap().extend_from_slice(bytes);
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    /// Returns the events of the app that `work` writes on this thread.
    pub fn capture_logs(work: impl FnOnce()) -> String {
        let logs = Captured::default();
        let writer = logs.clone();
        let subscriber = tracing_subscriber::fmt()
            .with_max_level(tracing::Level::TRACE)
            .with_ansi(false)
            .with_writer(move || writer.clone())
            .finish();

        // While only one subscriber exists, `tracing` asks the subscriber of
        // the thread that reaches an event first and keeps the answer. That can
        // be the thread of another test, which has none. A second one prevents
        // it.
        let _second = tracing::Dispatch::new(tracing::subscriber::NoSubscriber::default());

        tracing::subscriber::with_default(subscriber, work);

        let logs = String::from_utf8(logs.0.lock().unwrap().clone()).unwrap();
        // The network crates log through this subscriber only because it has no
        // filter of the app. `logging` tests that filter.
        logs.lines()
            .filter(|line| line.contains("delidev_lib"))
            .collect::<Vec<_>>()
            .join("\n")
    }
}
