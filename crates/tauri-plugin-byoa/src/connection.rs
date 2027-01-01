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
    lines: Option<mpsc::Sender<String>>,
    gate: Arc<Gate>,
}

/// Coordinates line delivery with the close of a connection.
///
/// A line is admitted only while the connection is open. It stays pending
/// until its `emit` callback begins. A close marks the connection closed
/// under the state lock and waits only until each admitted line begins its
/// callback; it does not wait for a callback to return. The callback can
/// close its connection, and a channel send can wait for the thread that
/// closes it, so waiting for the callback would deadlock.
#[derive(Default)]
struct Gate {
    closed: AtomicBool,
    state: Mutex<GateState>,
    ready: Condvar,
}

#[derive(Default)]
struct GateState {
    pending: usize,
    /// Number of threads that wait for pending lines to enter `emit`. Tests
    /// use it to observe a close that is parked in `wait_started`.
    #[cfg(test)]
    waiting: usize,
}

impl Gate {
    fn lock(&self) -> MutexGuard<'_, GateState> {
        // The state stays valid after a panic in another thread.
        self.state.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Marks the connection closed. The caller holds the connection map lock,
    /// so the supervisor cannot observe an entry removed by close as open.
    fn request_close(&self) {
        let _state = self.lock();
        self.closed.store(true, Ordering::Release);
    }

    /// Waits until each admitted line begins its `emit` callback. A line whose
    /// callback is already running is not waited for.
    fn wait_started(&self) {
        let mut state = self.lock();
        #[cfg(test)]
        {
            state.waiting += 1;
            self.ready.notify_all();
        }
        while state.pending > 0 {
            state = self
                .ready
                .wait(state)
                .unwrap_or_else(PoisonError::into_inner);
        }
        #[cfg(test)]
        {
            state.waiting -= 1;
            self.ready.notify_all();
        }
    }

    fn is_closed(&self) -> bool {
        self.closed.load(Ordering::Acquire)
    }

    /// Admits one line unless the connection closed. A close waits until the
    /// returned guard enters `emit` or drops.
    fn admit(&self) -> Option<Admitted<'_>> {
        let mut state = self.lock();
        if self.closed.load(Ordering::Acquire) {
            return None;
        }
        state.pending += 1;
        Some(Admitted {
            gate: self,
            entered: false,
        })
    }

    /// Passes one line unless the connection closed. Returns `false` when the
    /// connection is closed. A close waits until an admitted line begins its
    /// `emit` callback, and does not wait for that callback to return.
    fn pass(&self, line: String, emit: &impl Fn(Event)) -> bool {
        let Some(admitted) = self.admit() else {
            return false;
        };
        admitted.enter(|| emit(Event::Line { line }));
        true
    }
}

/// An admitted line whose `emit` callback has not started.
struct Admitted<'a> {
    gate: &'a Gate,
    entered: bool,
}

impl Admitted<'_> {
    fn enter(mut self, emit: impl FnOnce()) {
        // First action of callback entry: leave the pending set, wake close
        // waiters, and invoke the callback at once. The state lock is released
        // before the callback runs, so the callback can close its connection
        // or wait on the thread that closes it without waiting for itself.
        let mut state = self.gate.lock();
        state.pending -= 1;
        self.entered = true;
        if state.pending == 0 {
            self.gate.ready.notify_all();
        }
        drop(state);
        emit();
    }
}

impl Drop for Admitted<'_> {
    fn drop(&mut self) {
        if self.entered {
            return;
        }
        let mut state = self.gate.lock();
        state.pending -= 1;
        if state.pending == 0 {
            self.gate.ready.notify_all();
        }
    }
}

impl State {
    fn open(&self) -> MutexGuard<'_, HashMap<u32, Connection>> {
        // The map stays valid after a panic in another thread.
        self.open.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// Removes the connection and returns why it ended. The supervisor calls
    /// this after `supervise` returns. The map lock orders it with close,
    /// which marks the connection closed while the map lock is held.
    fn end(&self, id: u32, gate: &Gate) -> CloseReason {
        let mut open = self.open();
        open.remove(&id);
        if gate.is_closed() {
            CloseReason::Closed
        } else {
            CloseReason::UnexpectedExit
        }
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
            lines: Some(lines),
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
            let reason = state.end(id, &gate);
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
        connection
            .lines
            .as_ref()
            .ok_or(NotConnected)?
            .send(line)
            .map_err(|_| NotConnected)
    }

    /// Closes stdin. `byoa` then stops its runs and exits, and the `Closed`
    /// event follows. Once this starts, the plugin admits no new line. A line
    /// that is already in `emit` finishes without blocking this call.
    pub fn close(&self, webview: &str, id: u32) {
        let gate = {
            let mut open = self.0.open();
            let Some(connection) = open
                .get_mut(&id)
                .filter(|connection| connection.owner.webview == webview)
            else {
                return;
            };
            connection.gate.request_close();
            // The writer thread closes stdin when the sender is dropped.
            connection.lines = None;
            Arc::clone(&connection.gate)
        };
        gate.wait_started();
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
        let gates: Vec<_> = {
            let mut open = self.0.open();
            let mut gates = Vec::new();
            for connection in open.values_mut() {
                if matches(connection) {
                    connection.gate.request_close();
                    // The writer thread closes stdin when the sender drops.
                    connection.lines = None;
                    gates.push(Arc::clone(&connection.gate));
                }
            }
            gates
        };
        for gate in &gates {
            gate.wait_started();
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
    fn batch_close_marks_the_connection_closed_before_the_supervisor_ends() {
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
                lines: Some(lines),
                gate: Arc::clone(&gate),
            },
        );

        // Hold the gate state so `request_close` pauses after the selector
        // finds the connection while close_where still holds the map lock.
        let held = gate.lock();
        let (selected_tx, selected) = mpsc::channel();
        let closer = {
            let connections = connections.clone();
            thread::spawn(move || {
                connections.close_where(|_| {
                    let _ = selected_tx.send(());
                    true
                });
            })
        };
        selected.recv_timeout(Duration::from_secs(30)).unwrap();
        // End the connection through the same path the supervisor uses.
        let supervisor = {
            let connections = connections.clone();
            let gate = Arc::clone(&gate);
            thread::spawn(move || connections.0.end(id, &gate))
        };
        drop(held);
        closer.join().unwrap();
        assert_eq!(supervisor.join().unwrap(), CloseReason::Closed);
    }

    #[test]
    fn close_waits_until_an_admitted_line_enters_emit() {
        let gate = Arc::new(Gate::default());
        let admitted = gate.admit().expect("an open gate admits a line");
        assert_eq!(gate.lock().pending, 1);
        let (done_tx, done) = mpsc::channel();
        let closer = {
            let gate = Arc::clone(&gate);
            thread::spawn(move || {
                gate.request_close();
                gate.wait_started();
                let _ = done_tx.send(());
            })
        };
        // Observe the parked close. It cannot return while the admitted line
        // is pending in the callback entry path.
        let mut state = gate.lock();
        while state.waiting == 0 {
            state = gate
                .ready
                .wait(state)
                .unwrap_or_else(PoisonError::into_inner);
        }
        assert_eq!(state.pending, 1);
        assert!(gate.is_closed());
        drop(state);
        assert!(done.try_recv().is_err());

        // The admitted line enters its callback. Only then can close return.
        let (entered_tx, entered) = mpsc::channel();
        admitted.enter(|| {
            let _ = entered_tx.send(());
        });
        entered.recv_timeout(Duration::from_secs(30)).unwrap();
        done.recv_timeout(Duration::from_secs(30)).unwrap();
        closer.join().unwrap();

        // After close returns, no new line starts its callback.
        let ran = AtomicBool::new(false);
        assert!(!gate.pass("late".into(), &|_| {
            ran.store(true, Ordering::Relaxed);
        }));
        assert!(!ran.load(Ordering::Relaxed));
    }

    #[test]
    fn concurrent_closes_wait_until_an_admitted_line_enters_emit() {
        let gate = Arc::new(Gate::default());
        let admitted = gate.admit().expect("an open gate admits a line");
        let (done_tx, done) = mpsc::channel();
        let closers: Vec<_> = (0..2)
            .map(|_| {
                let gate = Arc::clone(&gate);
                let done_tx = done_tx.clone();
                thread::spawn(move || {
                    gate.request_close();
                    gate.wait_started();
                    let _ = done_tx.send(());
                })
            })
            .collect();
        // Both closes wait for the same admitted line.
        let mut state = gate.lock();
        while state.waiting < 2 {
            state = gate
                .ready
                .wait(state)
                .unwrap_or_else(PoisonError::into_inner);
        }
        assert_eq!(state.pending, 1);
        drop(state);
        assert!(done.try_recv().is_err());

        admitted.enter(|| {});
        for _ in 0..2 {
            done.recv_timeout(Duration::from_secs(30)).unwrap();
        }
        for closer in closers {
            closer.join().unwrap();
        }
        let ran = AtomicBool::new(false);
        assert!(!gate.pass("late".into(), &|_| {
            ran.store(true, Ordering::Relaxed);
        }));
        assert!(!ran.load(Ordering::Relaxed));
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
