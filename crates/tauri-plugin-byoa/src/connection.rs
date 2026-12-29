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
    delivery: Arc<Delivery>,
}

impl Connection {
    fn begin_close(&mut self) -> Arc<Delivery> {
        {
            let _handoff = self.delivery.channel.pending();
            self.delivery.closing.store(true, Ordering::Release);
        }
        self.lines = None;
        Arc::clone(&self.delivery)
    }
}

impl State {
    fn open(&self) -> MutexGuard<'_, HashMap<u32, Connection>> {
        // The map stays valid after a panic in another thread.
        self.open.lock().unwrap_or_else(PoisonError::into_inner)
    }

    fn finish_close(&self, id: u32, delivery: &Arc<Delivery>) {
        let channel = &delivery.channel;
        // Close only waits for an admitted send to enter Tauri's body resolver.
        // Keep the registry unlocked so another connection can close meanwhile.
        drop(
            channel
                .entered
                .wait_while(channel.pending(), |pending| *pending)
                .unwrap_or_else(PoisonError::into_inner),
        );
        let mut open = self.open();
        if open
            .get(&id)
            .is_some_and(|connection| Arc::ptr_eq(&connection.delivery, delivery))
        {
            open.remove(&id);
        }
    }
}

#[derive(Default)]
pub(crate) struct Delivery {
    closing: AtomicBool,
    channel: Arc<ChannelEntry>,
}

#[derive(Default)]
struct ChannelEntry {
    pending: Mutex<bool>,
    entered: Condvar,
}

impl ChannelEntry {
    fn pending(&self) -> MutexGuard<'_, bool> {
        self.pending.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

pub(crate) struct ChannelHandoff(Arc<ChannelEntry>);

impl Drop for ChannelHandoff {
    fn drop(&mut self) {
        *self.0.pending() = false;
        self.0.entered.notify_all();
    }
}

impl Delivery {
    fn emit(&self, event: Event, emit: impl FnOnce(Event)) {
        // A line admitted here can finish even if a close is requested next.
        if matches!(event, Event::Closed { .. }) || !self.closing.load(Ordering::Acquire) {
            emit(event);
        }
    }

    pub(crate) fn begin_channel_send(&self) -> Option<ChannelHandoff> {
        let mut pending = self.channel.pending();
        if self.closing.load(Ordering::Acquire) {
            return None;
        }
        // One supervisor owns all the sends for this connection.
        debug_assert!(!*pending);
        *pending = true;
        Some(ChannelHandoff(Arc::clone(&self.channel)))
    }
}

impl Connections {
    /// Starts `byoa` for a webview. `emit` gets the events in their order.
    /// Close requests return without waiting for callbacks. A line admitted
    /// before the request can finish before the terminal `Closed` event.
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
        self.connect_with_delivery(owner, policy, move |delivery, event| {
            delivery.emit(event, &emit);
        })
    }

    pub(crate) fn connect_with_delivery(
        &self,
        owner: Owner,
        policy: impl FnOnce() -> Policy,
        emit: impl Fn(&Delivery, Event) + Send + 'static,
    ) -> Result<u32, CloseReason> {
        let (lines, receiver) = mpsc::channel();
        let delivery = Arc::new(Delivery::default());
        let id = self.0.next.fetch_add(1, Ordering::Relaxed);
        let connection = Connection {
            owner,
            lines: Some(lines),
            delivery: Arc::clone(&delivery),
        };
        self.0.open().insert(id, connection);
        let mut child = start(&policy(), &delivery.closing).inspect_err(|_| {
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
            let pass = |line| emit(&delivery, Event::Line { line });
            let disconnect = || drop(state.open().remove(&id));
            let code = supervise(&mut child, &delivery.closing, &received, pass, &disconnect);
            disconnect();
            let reason = if delivery.closing.load(Ordering::Acquire) {
                CloseReason::Closed
            } else {
                CloseReason::UnexpectedExit
            };
            tracing::info!(connection = id, ?reason, ?code, "byoa_ended");
            emit(&delivery, Event::Closed { reason });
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

    /// Stops admitting output and requests stdin closure without waiting for
    /// callbacks. `byoa` then stops its runs and exits, and `Closed` follows.
    pub fn close(&self, webview: &str, id: u32) {
        let delivery = self
            .0
            .open()
            .get_mut(&id)
            .filter(|connection| connection.owner.webview == webview)
            .map(Connection::begin_close);
        if let Some(delivery) = delivery {
            self.0.finish_close(id, &delivery);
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
        let deliveries: Vec<_> = self
            .0
            .open()
            .iter_mut()
            .filter(|(_, connection)| matches(connection))
            .map(|(&id, connection)| (id, connection.begin_close()))
            .collect();
        for (id, delivery) in deliveries {
            self.0.finish_close(id, &delivery);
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

/// Forwards lines while the connection is open, drains output during shutdown,
/// and returns the process exit code. Kills a process that misses its deadline.
fn supervise(
    child: &mut Child,
    closing: &AtomicBool,
    lines: &mpsc::Receiver<String>,
    pass: impl Fn(String),
    disconnect: &impl Fn(),
) -> Option<i32> {
    let pass_if_open = |line| {
        if !closing.load(Ordering::Acquire) {
            pass(line);
        }
    };
    let mut output_ended = false;
    let mut deadline = None;
    let code = loop {
        match lines.recv_timeout(POLL_INTERVAL) {
            Ok(line) => {
                pass_if_open(line);
                if !closing.load(Ordering::Acquire) {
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
        pass_if_open(line);
    }
    code
}

#[cfg(test)]
mod tests {
    use tauri::{
        WebviewUrl, WebviewWindowBuilder,
        ipc::{Channel, InvokeResponseBody, IpcResponse, JavaScriptChannelId},
        test::{mock_builder, mock_context, noop_assets},
    };

    use super::*;
    use crate::{ChannelEvent, send_channel_event};

    fn line(line: &str) -> Event {
        Event::Line { line: line.into() }
    }

    fn closed() -> Event {
        Event::Closed {
            reason: CloseReason::Closed,
        }
    }

    fn register_delivery(connections: &Connections, id: u32, webview: &str) -> Arc<Delivery> {
        let delivery = Arc::new(Delivery::default());
        let (lines, _) = mpsc::channel();
        connections.0.open().insert(
            id,
            Connection {
                owner: Owner {
                    webview: webview.into(),
                    window: "window".into(),
                },
                lines: Some(lines),
                delivery: Arc::clone(&delivery),
            },
        );
        delivery
    }

    #[test]
    fn tauri_interceptor_runs_off_the_application_thread() {
        let connections = Connections::default();
        let first = register_delivery(&connections, 0, "main");
        let second = register_delivery(&connections, 1, "other");
        let (entered, waiting) = mpsc::channel();
        let (resume, application_work) = mpsc::channel();
        let application_work = Mutex::new(application_work);
        let (sent, events) = mpsc::channel();
        let application = thread::current().id();
        let reentrant = connections.clone();
        let app = mock_builder()
            .channel_interceptor(move |_, callback, index, body| {
                assert_ne!(thread::current().id(), application);
                let event: Event = body.clone().deserialize().unwrap();
                if event == line("pause") {
                    entered.send(()).unwrap();
                    application_work
                        .lock()
                        .unwrap()
                        .recv_timeout(Duration::from_secs(10))
                        .unwrap();
                } else if event == line("close from interceptor") {
                    reentrant.close("other", 1);
                }
                sent.send((callback.0, index, event)).unwrap();
                true
            })
            .build(mock_context(noop_assets()))
            .unwrap();
        let webview = WebviewWindowBuilder::new(&app, "main", WebviewUrl::default())
            .build()
            .unwrap();
        let first_channel = "__CHANNEL__:1"
            .parse::<JavaScriptChannelId>()
            .unwrap()
            .channel_on(webview.as_ref().clone());
        let second_channel = "__CHANNEL__:2"
            .parse::<JavaScriptChannelId>()
            .unwrap()
            .channel_on(webview.as_ref().clone());
        let first_worker = thread::spawn(move || {
            send_channel_event(&first_channel, &first, line("pause")).unwrap();
            send_channel_event(&first_channel, &first, line("late")).unwrap();
            send_channel_event(&first_channel, &first, closed()).unwrap();
        });
        waiting.recv_timeout(Duration::from_secs(5)).unwrap();
        connections.close("main", 0);

        let second_worker = thread::spawn(move || {
            send_channel_event(&second_channel, &second, line("close from interceptor")).unwrap();
            send_channel_event(&second_channel, &second, line("late")).unwrap();
            send_channel_event(&second_channel, &second, closed()).unwrap();
        });
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            (2, 0, line("close from interceptor"))
        );
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            (2, 1, closed())
        );
        resume.send(()).unwrap();
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            (1, 0, line("pause"))
        );
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            (1, 1, closed())
        );
        first_worker.join().unwrap();
        second_worker.join().unwrap();
        assert_eq!(events.try_recv(), Err(mpsc::TryRecvError::Empty));
    }

    #[test]
    fn close_waits_for_an_admitted_send_to_enter_tauri() {
        struct ObservedResponse {
            event: ChannelEvent,
            entered: Arc<AtomicBool>,
        }

        impl IpcResponse for ObservedResponse {
            fn body(self) -> tauri::Result<InvokeResponseBody> {
                self.entered.store(true, Ordering::Release);
                self.event.body()
            }
        }

        let connections = Connections::default();
        let delivery = register_delivery(&connections, 0, "main");
        let other = register_delivery(&connections, 1, "other");
        let entered = Arc::new(AtomicBool::new(false));
        let (claimed, ready) = mpsc::channel();
        let (release, proceed) = mpsc::channel();
        let (sent, events) = mpsc::channel();
        let channel = Channel::new(move |body| {
            sent.send(body.deserialize::<Event>()?).unwrap();
            Ok(())
        });
        let sender = thread::spawn({
            let delivery = Arc::clone(&delivery);
            let entered = Arc::clone(&entered);
            move || {
                let body = line("admitted").body().unwrap();
                let handoff = delivery.begin_channel_send().unwrap();
                claimed.send(()).unwrap();
                proceed.recv_timeout(Duration::from_secs(5)).unwrap();
                channel
                    .send(ObservedResponse {
                        event: ChannelEvent {
                            body,
                            handoff: Some(handoff),
                        },
                        entered,
                    })
                    .unwrap();
            }
        });
        ready.recv_timeout(Duration::from_secs(5)).unwrap();
        let closers = [0, 1].map(|_| {
            let connections = connections.clone();
            let entered = Arc::clone(&entered);
            thread::spawn(move || {
                connections.close("main", 0);
                assert!(entered.load(Ordering::Acquire));
            })
        });
        let deadline = Instant::now() + Duration::from_secs(5);
        while !delivery.closing.load(Ordering::Acquire) {
            assert!(Instant::now() < deadline, "close did not stop admission");
            thread::yield_now();
        }
        assert!(delivery.begin_channel_send().is_none());
        connections.close("other", 1);
        assert!(other.begin_channel_send().is_none());
        release.send(()).unwrap();
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            line("admitted")
        );
        for closer in closers {
            closer.join().unwrap();
        }
        sender.join().unwrap();
    }

    #[test]
    fn close_before_callback_admission_discards_the_line() {
        let connections = Connections::default();
        let delivery = register_delivery(&connections, 0, "main");
        let (ready, buffered) = mpsc::channel();
        let (resume, admit) = mpsc::channel();
        let (sent, events) = mpsc::channel();
        let worker = thread::spawn(move || {
            ready.send(()).unwrap();
            admit.recv_timeout(Duration::from_secs(5)).unwrap();
            delivery.emit(line("buffered"), |event| sent.send(event).unwrap());
        });
        buffered.recv_timeout(Duration::from_secs(5)).unwrap();
        connections.close("main", 0);
        resume.send(()).unwrap();
        worker.join().unwrap();
        assert_eq!(events.try_recv(), Err(mpsc::TryRecvError::Disconnected));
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
