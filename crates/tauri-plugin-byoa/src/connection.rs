// SPDX-License-Identifier: Apache-2.0

use std::{
    collections::HashMap,
    io::{BufRead, BufReader, Write},
    path::Path,
    process::{Child, ChildStdin, Command, Stdio},
    sync::{
        Arc, Condvar, Mutex, MutexGuard, PoisonError,
        atomic::{AtomicBool, AtomicU32, Ordering},
        mpsc,
    },
    thread,
    time::{Duration, Instant},
};

use serde::{Deserialize, Serialize};

use crate::{Policy, find};

/// The time that `byoa` has to exit after its stdin closed. `byoa` limits its
/// own stop to 25 seconds, also when the application ended and this limit
/// cannot apply anymore.
const STOP_TIMEOUT: Duration = Duration::from_secs(30);
/// The time to read the last lines after the process ended. Another process
/// can keep its output open.
const DRAIN_TIMEOUT: Duration = Duration::from_secs(2);
const POLL_INTERVAL: Duration = Duration::from_millis(20);

/// A message for the web content.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case", tag = "type")]
pub enum Event {
    /// One `ServerMessage` as JSON.
    Line { line: String },
    /// The last event of a connection.
    Closed { reason: CloseReason },
}

/// Why a connection ended. The values are the same as in the TypeScript enum
/// `TransportCloseReason`.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum CloseReason {
    CommandNotFound,
    StartFailed,
    UnexpectedExit,
    Closed,
}

/// The connection does not exist, or its process ended.
#[derive(Debug, PartialEq, Eq, Serialize)]
pub struct NotConnected;

/// The connections of an application. Each one has its own `byoa` process.
#[derive(Clone, Default)]
pub struct Connections(Arc<State>);

#[derive(Default)]
struct State {
    next: AtomicU32,
    open: Mutex<HashMap<u32, Connection>>,
    delivered: Condvar,
}

/// The webview that opened a connection. No other webview can use it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Owner {
    /// The label of the webview.
    pub webview: String,
    /// The label of its window, which can hold several webviews.
    pub window: String,
}

struct Connection {
    owner: Owner,
    lines: Option<mpsc::Sender<String>>,
    closing: Arc<AtomicBool>,
    delivering: Option<thread::ThreadId>,
}

impl State {
    fn open(&self) -> MutexGuard<'_, HashMap<u32, Connection>> {
        // The map stays valid after a panic in another thread.
        self.open.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn begin_line(&self, id: u32) -> Option<Delivery<'_>> {
        let mut open = self.open();
        let connection = open.get_mut(&id)?;
        connection.lines.as_ref()?;
        connection.delivering = Some(thread::current().id());
        Some(Delivery { state: self, id })
    }
}

// Only the supervisor delivers lines. Keep the delivery registered across the
// callback, including unwinding, without holding the map lock in user code.
struct Delivery<'a> {
    state: &'a State,
    id: u32,
}

impl Drop for Delivery<'_> {
    fn drop(&mut self) {
        if let Some(connection) = self.state.open().get_mut(&self.id) {
            connection.delivering = None;
            if connection.lines.is_none() {
                self.state.delivered.notify_all();
            }
        }
    }
}

impl Connections {
    /// Starts `byoa` for a webview. `emit` gets the events in their order.
    ///
    /// Closing a connection can wait for a line callback in progress. The
    /// callback can close connections directly, but must not block waiting
    /// for another thread to close its connection.
    ///
    /// The connection belongs to the webview from the start of this call, also
    /// while `policy` runs. When the webview ends in this time, the call
    /// returns [`CloseReason::Closed`], or the new process stops at once.
    pub fn connect(
        &self,
        owner: Owner,
        policy: impl FnOnce() -> Policy,
        emit: impl Fn(Event) + Send + 'static,
    ) -> Result<u32, CloseReason> {
        let (lines, receiver) = mpsc::channel();
        let closing = Arc::new(AtomicBool::new(false));
        let id = self.0.next.fetch_add(1, Ordering::Relaxed);
        let connection = Connection {
            owner,
            lines: Some(lines),
            closing: Arc::clone(&closing),
            delivering: None,
        };
        self.0.open().insert(id, connection);
        let mut child = start(&policy(), &closing).inspect_err(|_| {
            self.0.open().remove(&id);
        })?;
        let (Some(stdin), Some(stdout), Some(stderr)) =
            (child.stdin.take(), child.stdout.take(), child.stderr.take())
        else {
            unreachable!("the process starts with three pipes");
        };
        tracing::info!(connection = id, pid = child.id(), "byoa_started");

        thread::spawn(move || write_lines(stdin, &receiver));
        // The log of byoa has no prompt, path or credential.
        thread::spawn(move || {
            read_log(BufReader::new(stderr), |line| {
                tracing::info!(connection = id, "{line}");
            });
        });
        let (output, received) = mpsc::channel();
        thread::spawn(move || read_lines(BufReader::new(stdout), &output));
        let state = Arc::clone(&self.0);
        thread::spawn(move || {
            // Pass the lines here, so that the last event follows all of them.
            let pass = |line| {
                if let Some(_delivery) = state.begin_line(id) {
                    emit(Event::Line { line });
                }
            };
            // Without the connection, stdin closes.
            let disconnect = || drop(state.open().remove(&id));
            let code = supervise(&mut child, &closing, &received, pass, &disconnect);
            disconnect();
            let reason = if closing.load(Ordering::Acquire) {
                CloseReason::Closed
            } else {
                CloseReason::UnexpectedExit
            };
            tracing::info!(connection = id, ?reason, ?code, "byoa_ended");
            emit(Event::Closed { reason });
        });
        Ok(id)
    }

    /// Sends one line. It does not wait until `byoa` reads the line.
    pub fn send(&self, webview: &str, id: u32, line: String) -> Result<(), NotConnected> {
        // A line feed would start a second message.
        if line.contains(['\n', '\r']) {
            return Err(NotConnected);
        }
        let open = self.0.open();
        let lines = open
            .get(&id)
            .filter(|connection| connection.owner.webview == webview)
            .and_then(|connection| connection.lines.as_ref())
            .ok_or(NotConnected)?;
        lines.send(line).map_err(|_| NotConnected)
    }

    /// Stops passing lines and closes stdin. `byoa` then stops its runs and
    /// exits, and the `Closed` event follows.
    pub fn close(&self, webview: &str, id: u32) {
        self.close_where(|key, owner| key == id && owner.webview == webview);
    }

    /// Closes the connections of a webview that loads another page.
    pub fn close_webview(&self, webview: &str) {
        self.close_where(|_, owner| owner.webview == webview);
    }

    /// Closes the connections of all webviews in a window that ended.
    pub fn close_window(&self, window: &str) {
        self.close_where(|_, owner| owner.window == window);
    }

    /// Closes all connections. The processes end on their own, so the
    /// application does not wait for them.
    pub fn close_all(&self) {
        self.close_where(|_, _| true);
    }

    fn close_where(&self, matches: impl Fn(u32, &Owner) -> bool) {
        let caller = thread::current().id();
        let mut open = self.0.open();
        let mut pending = Vec::new();
        for (&id, connection) in open.iter_mut() {
            // A close from a callback proves that callback has already started.
            // Never wait for it to return, even if two callbacks close each
            // other.
            if connection.delivering == Some(caller) {
                connection.delivering = None;
                self.0.delivered.notify_all();
            }
            if matches(id, &connection.owner) {
                connection.closing.store(true, Ordering::Release);
                // Drop the sender to close stdin. Keep the entry until
                // disconnect so concurrent closes also wait for any delivery in
                // progress.
                connection.lines.take();
                if connection.delivering.is_some() {
                    pending.push(id);
                }
            }
        }
        // A supervisor can be preempted between begin_line and the callback.
        // Wait only for those deliveries, never for the process to exit.
        while pending.iter().any(|id| {
            open.get(id)
                .is_some_and(|connection| connection.delivering.is_some())
        }) {
            open = self
                .0
                .delivered
                .wait(open)
                .unwrap_or_else(PoisonError::into_inner);
        }
    }
}

fn start(policy: &Policy, closing: &AtomicBool) -> Result<Child, CloseReason> {
    let Some(program) = find::command(policy.command.as_deref()) else {
        tracing::info!("byoa_command_not_found");
        return Err(CloseReason::CommandNotFound);
    };
    if closing.load(Ordering::Acquire) {
        return Err(CloseReason::Closed);
    }
    spawn(&program, policy).map_err(|error| {
        tracing::error!(kind = ?error.kind(), "byoa_start_failed");
        CloseReason::StartFailed
    })
}

fn spawn(program: &Path, policy: &Policy) -> std::io::Result<Child> {
    let mut command = Command::new(program);
    command
        .args(policy.arguments())
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        // CREATE_NO_WINDOW: byoa and its agents are console programs.
        command.creation_flags(0x0800_0000);
    }
    command.spawn()
}

fn write_lines(mut stdin: ChildStdin, lines: &mpsc::Receiver<String>) {
    while let Ok(mut line) = lines.recv() {
        line.push('\n');
        if stdin.write_all(line.as_bytes()).is_err() {
            return;
        }
    }
}

fn read_lines(mut stdout: impl BufRead, output: &mpsc::Sender<String>) {
    let mut line = Vec::new();
    loop {
        line.clear();
        match stdout.read_until(b'\n', &mut line) {
            Ok(0) | Err(_) => return,
            Ok(_) => {}
        }
        let text = String::from_utf8_lossy(&line);
        let text = text.trim_end_matches(['\n', '\r']);
        if !text.is_empty() && output.send(text.to_owned()).is_err() {
            return;
        }
    }
}

/// Passes each line of the log of `byoa` to `log` until it ends. Bytes that
/// are not valid UTF-8 are replaced. They must not end the reader, because this
/// closes the pipe that `byoa` writes to.
fn read_log(mut stderr: impl BufRead, mut log: impl FnMut(&str)) {
    let mut line = Vec::new();
    loop {
        line.clear();
        match stderr.read_until(b'\n', &mut line) {
            Ok(0) | Err(_) => return,
            Ok(_) => {}
        }
        let text = line.strip_suffix(b"\n").map_or(line.as_slice(), |text| {
            text.strip_suffix(b"\r").unwrap_or(text)
        });
        log(&String::from_utf8_lossy(text));
    }
}

/// Passes the lines until the process ends, and returns its exit code. A
/// process that does not end after its connection closed is killed.
fn supervise(
    child: &mut Child,
    closing: &AtomicBool,
    lines: &mpsc::Receiver<String>,
    pass: impl Fn(String),
    disconnect: &impl Fn(),
) -> Option<i32> {
    let mut output_ended = false;
    let mut deadline = None;
    let code = loop {
        match lines.recv_timeout(POLL_INTERVAL) {
            Ok(line) => {
                if !closing.load(Ordering::Acquire) {
                    pass(line);
                    continue;
                }
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(mpsc::RecvTimeoutError::Disconnected) => {
                if !output_ended {
                    // Without its output, byoa cannot work anymore.
                    output_ended = true;
                    disconnect();
                }
                thread::sleep(POLL_INTERVAL);
            }
        }
        match child.try_wait() {
            Ok(Some(status)) => break status.code(),
            Ok(None) => {}
            Err(_) => break None,
        }
        if output_ended || closing.load(Ordering::Acquire) {
            let end = *deadline.get_or_insert_with(|| Instant::now() + STOP_TIMEOUT);
            if Instant::now() >= end {
                tracing::warn!("byoa_killed");
                let _ = child.kill();
                break child.wait().ok().and_then(|status| status.code());
            }
        }
    };
    let end = Instant::now() + DRAIN_TIMEOUT;
    while let Ok(line) = lines.recv_timeout(end.saturating_duration_since(Instant::now())) {
        if !closing.load(Ordering::Acquire) {
            pass(line);
        }
    }
    code
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn close_waits_for_a_line_admitted_before_the_callback() {
        let connections = Connections::default();
        let (lines, stdin) = mpsc::channel();
        connections.0.open().insert(
            0,
            Connection {
                owner: Owner {
                    webview: "main".into(),
                    window: "window".into(),
                },
                lines: Some(lines),
                closing: Arc::default(),
                delivering: None,
            },
        );
        let delivery = connections.0.begin_line(0).unwrap();
        let (done, closed) = mpsc::channel();
        let other = connections.clone();
        thread::spawn(move || {
            other.close_webview("main");
            done.send(()).unwrap();
        });
        // Dropping the sender proves the other thread has begun the close.
        assert_eq!(
            stdin.recv_timeout(STOP_TIMEOUT),
            Err(mpsc::RecvTimeoutError::Disconnected)
        );
        assert!(connections.0.begin_line(0).is_none());
        assert_eq!(closed.try_recv(), Err(mpsc::TryRecvError::Empty));
        drop(delivery);
        closed.recv_timeout(STOP_TIMEOUT).unwrap();
    }

    #[test]
    fn reads_the_log_past_invalid_utf8() {
        let mut lines = Vec::new();
        read_log(&b"first\r\n\xff\xfe invalid\nthird\n\nlast"[..], |line| {
            lines.push(line.to_owned())
        });
        assert_eq!(
            lines,
            ["first", "\u{fffd}\u{fffd} invalid", "third", "", "last"]
        );
    }
}
