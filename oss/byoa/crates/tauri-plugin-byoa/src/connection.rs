// SPDX-License-Identifier: Apache-2.0

//! One running `byoa serve --stdio`.

use std::{
    ffi::OsString,
    io::{BufRead, BufReader, Write},
    path::Path,
    process::{Child, ChildStdin, Command, Stdio},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

use serde::Serialize;

use crate::lock;

/// The maximum length of a protocol line without its line feed.
const MAX_LINE: usize = 4 << 20;

/// `byoa` stops its agents in 5 seconds after its stdin closed.
const EXIT_TIMEOUT: Duration = Duration::from_secs(10);

const EXIT_POLL: Duration = Duration::from_millis(50);

/// What the plugin sends to the webview.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(tag = "type", rename_all = "camelCase")]
pub enum Event {
    /// One `ServerMessage` as a JSON line.
    Message { line: String },
    /// The connection ended. It is the last event.
    Closed { reason: CloseReason },
}

/// Why an open connection ended.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum CloseReason {
    /// The application or the web content closed it.
    Closed,
    /// `byoa` ended by itself.
    Exited,
}

/// Why no connection opened.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, thiserror::Error)]
#[serde(rename_all = "camelCase")]
pub enum ConnectError {
    #[error("the byoa command is not installed")]
    NotFound,
    #[error("the byoa command did not start")]
    StartFailed,
}

/// Why a line was not sent.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, thiserror::Error)]
#[serde(rename_all = "camelCase")]
pub enum SendError {
    #[error("the connection is closed")]
    Closed,
    #[error("the message is not one line of at most 4 MiB")]
    InvalidLine,
}

pub(crate) struct Connection {
    /// `None` after the close. `byoa` ends when its stdin closes, also when
    /// this process ends without a close.
    stdin: Mutex<Option<ChildStdin>>,
    closing: AtomicBool,
}

impl Connection {
    pub(crate) fn open(
        program: &Path,
        arguments: &[OsString],
        on_event: impl Fn(Event) + Send + 'static,
    ) -> Result<Arc<Self>, ConnectError> {
        let mut command = Command::new(program);
        command
            .args(arguments)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped());
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;

            /// Without this flag, Windows opens a console window for `byoa`.
            const CREATE_NO_WINDOW: u32 = 0x0800_0000;
            command.creation_flags(CREATE_NO_WINDOW);
        }
        let mut child = command.spawn().map_err(|error| {
            tracing::error!(kind = ?error.kind(), "byoa did not start");
            ConnectError::StartFailed
        })?;
        tracing::info!(pid = child.id(), "byoa started");
        let (stdin, stdout, stderr) =
            (child.stdin.take(), child.stdout.take(), child.stderr.take());
        let connection = Arc::new(Self {
            stdin: Mutex::new(stdin),
            closing: AtomicBool::new(false),
        });
        if let Some(stderr) = stderr {
            // The log of byoa has no prompts and no agent output.
            thread::spawn(move || {
                for line in BufReader::new(stderr).lines().map_while(Result::ok) {
                    tracing::info!(target: "byoa", "{line}");
                }
            });
        }
        if let Some(stdout) = stdout {
            let connection = connection.clone();
            thread::spawn(move || {
                for line in BufReader::new(stdout).lines().map_while(Result::ok) {
                    on_event(Event::Message { line });
                }
                // The end of stdout can come before a close, for example after
                // a crash. The program must not stay in both cases.
                let reason = if connection.closing.load(Ordering::SeqCst) {
                    CloseReason::Closed
                } else {
                    CloseReason::Exited
                };
                drop(lock(&connection.stdin).take());
                wait(child);
                on_event(Event::Closed { reason });
            });
        }
        Ok(connection)
    }

    pub(crate) fn send(&self, line: &str) -> Result<(), SendError> {
        if line.len() > MAX_LINE || line.contains(['\n', '\r']) {
            return Err(SendError::InvalidLine);
        }
        let mut stdin = lock(&self.stdin);
        let pipe = stdin.as_mut().ok_or(SendError::Closed)?;
        let mut data = Vec::with_capacity(line.len() + 1);
        data.extend_from_slice(line.as_bytes());
        data.push(b'\n');
        pipe.write_all(&data).map_err(|_| SendError::Closed)
    }

    /// Closes stdin. The reader reports the end after `byoa` stopped its
    /// agents.
    pub(crate) fn close(self: &Arc<Self>) {
        self.closing.store(true, Ordering::SeqCst);
        let connection = self.clone();
        // A send that waits for a full pipe holds the lock.
        thread::spawn(move || drop(lock(&connection.stdin).take()));
    }
}

/// Waits for the exit and kills a program that stays.
fn wait(mut child: Child) {
    let begin = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                tracing::info!(pid = child.id(), code = status.code(), "byoa stopped");
                return;
            }
            Ok(None) if begin.elapsed() < EXIT_TIMEOUT => thread::sleep(EXIT_POLL),
            _ => {
                tracing::warn!(pid = child.id(), "byoa did not stop; killing it");
                let _ = child.kill();
                let _ = child.wait();
                return;
            }
        }
    }
}

#[cfg(all(test, unix))]
pub(crate) mod tests {
    use std::{
        fs,
        os::unix::fs::{PermissionsExt, symlink},
        path::PathBuf,
        sync::mpsc,
    };

    use super::*;

    /// Links the fake program. The name selects its behavior.
    pub(crate) fn program(dir: &Path, name: &str) -> PathBuf {
        let path = dir.join(name);
        symlink(
            concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/fake-byoa.sh"),
            &path,
        )
        .unwrap();
        path
    }

    fn open(name: &str) -> (Arc<Connection>, mpsc::Receiver<Event>, tempfile::TempDir) {
        let dir = tempfile::tempdir().unwrap();
        let (events, received) = mpsc::channel();
        let connection = Connection::open(
            &program(dir.path(), name),
            &["serve".into(), "--stdio".into()],
            move |event| {
                let _ = events.send(event);
            },
        )
        .unwrap();
        (connection, received, dir)
    }

    fn next(received: &mpsc::Receiver<Event>) -> Event {
        received.recv_timeout(Duration::from_secs(20)).unwrap()
    }

    fn message(line: &str) -> Event {
        Event::Message { line: line.into() }
    }

    #[test]
    fn lines_pass_without_a_change() {
        let (connection, received, _dir) = open("echo");
        assert_eq!(next(&received), message("serve --stdio"));
        let line = format!("{{\"id\":\"한\",\"text\":\"{}\"}}", "x".repeat(1 << 20));
        connection.send(&line).unwrap();
        assert_eq!(next(&received), message(&line));
        assert_eq!(connection.send("a\nb"), Err(SendError::InvalidLine));
        assert_eq!(
            connection.send(&"x".repeat(MAX_LINE + 1)),
            Err(SendError::InvalidLine)
        );
        connection.close();
        assert_eq!(
            next(&received),
            Event::Closed {
                reason: CloseReason::Closed
            }
        );
        assert_eq!(connection.send("late"), Err(SendError::Closed));
        assert!(received.recv_timeout(Duration::from_secs(5)).is_err());
    }

    #[test]
    fn an_unexpected_exit_has_its_own_reason() {
        let (connection, received, _dir) = open("exit");
        assert_eq!(next(&received), message("last"));
        assert_eq!(
            next(&received),
            Event::Closed {
                reason: CloseReason::Exited
            }
        );
        assert_eq!(connection.send("late"), Err(SendError::Closed));
    }

    #[test]
    fn a_program_that_cannot_run_did_not_start() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("fake");
        fs::write(&path, "#!/no/such/interpreter\n").unwrap();
        fs::set_permissions(&path, fs::Permissions::from_mode(0o755)).unwrap();
        assert!(matches!(
            Connection::open(&path, &[], |_| {}),
            Err(ConnectError::StartFailed)
        ));
    }

    #[test]
    fn the_events_have_a_stable_json_form() {
        let json = |event| serde_json::to_string(&event).unwrap();
        assert_eq!(json(message("{}")), r#"{"type":"message","line":"{}"}"#);
        assert_eq!(
            json(Event::Closed {
                reason: CloseReason::Exited
            }),
            r#"{"type":"closed","reason":"exited"}"#
        );
        assert_eq!(
            serde_json::to_string(&ConnectError::NotFound).unwrap(),
            r#""notFound""#
        );
    }
}
