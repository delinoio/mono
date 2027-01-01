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
    lines: mpsc::Sender<String>,
    gate: Arc<Gate>,
}

/// Coordinates the passage of lines with the close of a connection.
///
/// `pass` counts a line while `emit` runs. `close` marks the connection
/// closed under the same lock and waits until each counted line returns, so
/// no line can pass once `close` returns. `closed` stays readable without the
/// lock so the supervisor can confirm the close reason without waiting for a
/// line.
struct Gate {
    closed: AtomicBool,
    passes: Mutex<usize>,
    idle: Condvar,
}

impl Default for Gate {
    fn default() -> Self {
        Self {
            closed: AtomicBool::new(false),
            passes: Mutex::new(0),
            idle: Condvar::new(),
        }
    }
}

impl Gate {
    fn lock(&self) -> MutexGuard<'_, usize> {
        // The counter stays valid after a panic in another thread.
        self.passes.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Marks the connection closed. The caller holds the connection map lock,
    /// so a batch close cannot remove an entry while the supervisor still
    /// observes the connection as open.
    fn request_close(&self) {
        let _passes = self.lock();
        self.closed.store(true, Ordering::Release);
    }

    /// Waits until a line that passed before [`Self::request_close`] returns
    /// from `emit`.
    fn wait(&self) {
        let mut passes = self.lock();
        while *passes > 0 {
            passes = self
                .idle
                .wait(passes)
                .unwrap_or_else(PoisonError::into_inner);
        }
    }

    fn is_closed(&self) -> bool {
        self.closed.load(Ordering::Acquire)
    }

    /// Passes one line unless the connection closed. Returns `false` when the
    /// connection is closed. A line that passed finishes `emit` before a
    /// concurrent close returns.
    fn pass(&self, line: String, emit: &impl Fn(Event)) -> bool {
        let mut passes = self.lock();
        if self.closed.load(Ordering::Acquire) {
            return false;
        }
        *passes += 1;
        drop(passes);
        emit(Event::Line { line });
        let mut passes = self.lock();
        *passes -= 1;
        if *passes == 0 {
            self.idle.notify_all();
        }
        true
    }
}

impl State {
    fn open(&self) -> MutexGuard<'_, HashMap<u32, Connection>> {
        // The map stays valid after a panic in another thread.
        self.open.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

impl Connections {
    /// Starts `byoa` for a webview. `emit` gets the events in their order.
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
        let gate = Arc::new(Gate::default());
        let id = self.0.next.fetch_add(1, Ordering::Relaxed);
        let connection = Connection {
            owner,
            lines,
            gate: Arc::clone(&gate),
        };
        self.0.open().insert(id, connection);
        let mut child = start(&policy(), &gate).inspect_err(|_| {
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
            let pass = |line| gate.pass(line, &emit);
            // Without the connection, stdin closes.
            let disconnect = || drop(state.open().remove(&id));
            let code = supervise(&mut child, &gate, &received, pass, &disconnect);
            disconnect();
            let reason = if gate.is_closed() {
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
        let connection = open
            .get(&id)
            .filter(|connection| connection.owner.webview == webview)
            .ok_or(NotConnected)?;
        connection.lines.send(line).map_err(|_| NotConnected)
    }

    /// Closes stdin. `byoa` then stops its runs and exits, and the `Closed`
    /// event follows. A line that the plugin already sends finishes before
    /// this returns.
    pub fn close(&self, webview: &str, id: u32) {
        let connection = {
            let mut open = self.0.open();
            if open
                .get(&id)
                .is_some_and(|connection| connection.owner.webview == webview)
            {
                open.remove(&id)
                    .inspect(|connection| connection.gate.request_close())
            } else {
                None
            }
        };
        if let Some(connection) = connection {
            let gate = Arc::clone(&connection.gate);
            // The writer thread closes stdin when the connection drops.
            drop(connection);
            gate.wait();
        }
    }

    /// Closes the connections of a webview that loads another page.
    pub fn close_webview(&self, webview: &str) {
        self.close_where(|connection| connection.owner.webview == webview);
    }

    /// Closes the connections of all webviews in a window that ended.
    pub fn close_window(&self, window: &str) {
        self.close_where(|connection| connection.owner.window == window);
    }

    /// Closes all connections. The processes end on their own, so the
    /// application does not wait for them.
    pub fn close_all(&self) {
        self.close_where(|_| true);
    }

    fn close_where(&self, matches: impl Fn(&Connection) -> bool) {
        let ended: Vec<_> = {
            let mut open = self.0.open();
            open.extract_if(|_, connection| {
                let matched = matches(connection);
                if matched {
                    connection.gate.request_close();
                }
                matched
            })
            .collect()
        };
        let gates: Vec<_> = ended
            .into_iter()
            .map(|(_, connection)| Arc::clone(&connection.gate))
            .collect();
        for gate in &gates {
            gate.wait();
        }
    }
}

fn start(policy: &Policy, gate: &Gate) -> Result<Child, CloseReason> {
    let Some(program) = find::command(policy.command.as_deref()) else {
        tracing::info!("byoa_command_not_found");
        return Err(CloseReason::CommandNotFound);
    };
    if gate.is_closed() {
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

/// Passes the lines until the process ends, and returns its exit code. Once
/// the connection closes, the remaining output is read but not passed, so the
/// webview receives no more lines. A process that does not end after its
/// connection closed is killed.
fn supervise(
    child: &mut Child,
    gate: &Gate,
    lines: &mpsc::Receiver<String>,
    pass: impl Fn(String) -> bool,
    disconnect: &impl Fn(),
) -> Option<i32> {
    let mut output_ended = false;
    let mut deadline = None;
    let code = loop {
        match lines.recv_timeout(POLL_INTERVAL) {
            Ok(line) => {
                if pass(line) {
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
        if output_ended || gate.is_closed() {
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
        pass(line);
    }
    code
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn batch_close_marks_the_connection_closed_under_the_map_lock() {
        let connections = Connections::default();
        let gate = Arc::new(Gate::default());
        let (lines, _lines) = mpsc::channel();
        let id = 0;
        connections.0.open().insert(
            id,
            Connection {
                owner: Owner {
                    webview: "main".into(),
                    window: "window".into(),
                },
                lines,
                gate: Arc::clone(&gate),
            },
        );

        // Hold the pass lock so `request_close` pauses after a match. The
        // supervisor below must wait for the map lock until the connection is
        // marked closed, even when the map removal happened first.
        let passes = gate.lock();
        let (matched_tx, matched) = mpsc::channel();
        let closer = {
            let connections = connections.clone();
            thread::spawn(move || {
                connections.close_where(|_| {
                    let _ = matched_tx.send(());
                    true
                });
            })
        };
        matched.recv_timeout(Duration::from_secs(30)).unwrap();

        // End the connection the way the supervisor does after it finishes.
        let (result_tx, result) = mpsc::channel();
        let supervisor = {
            let state = Arc::clone(&connections.0);
            let gate = Arc::clone(&gate);
            thread::spawn(move || {
                drop(state.open().remove(&id));
                let _ = result_tx.send(gate.is_closed());
            })
        };
        // If close released the map lock before marking the connection closed,
        // the supervisor reports `false` here unless the order is wrong.
        let observed = result.recv_timeout(Duration::from_millis(200));
        drop(passes);
        closer.join().unwrap();
        supervisor.join().unwrap();
        let closed = match observed {
            Ok(closed) => closed,
            Err(_) => result.recv_timeout(Duration::from_secs(30)).unwrap(),
        };
        assert!(closed, "the supervisor observed an open connection");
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
