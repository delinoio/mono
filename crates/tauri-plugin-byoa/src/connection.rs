// SPDX-License-Identifier: Apache-2.0

use std::{
    collections::HashMap,
    io::{BufRead, BufReader, Write},
    path::Path,
    process::{Child, ChildStdin, Command, Stdio},
    sync::{
        Arc, Mutex, MutexGuard, PoisonError,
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
    delivery: Arc<Delivery>,
}

impl Connection {
    fn begin_close(&self) {
        // Stop admitting lines before removal drops the stdin sender.
        self.delivery.closing.store(true, Ordering::Release);
    }
}

impl State {
    fn open(&self) -> MutexGuard<'_, HashMap<u32, Connection>> {
        // The map stays valid after a panic in another thread.
        self.open.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

#[derive(Default)]
pub(crate) struct Delivery {
    closing: AtomicBool,
    channel_send: Mutex<ChannelSend>,
}

pub(crate) type DispatchTask = Box<dyn FnOnce() + Send>;

#[derive(Default)]
enum ChannelSend {
    #[default]
    Idle,
    Line {
        terminal: Option<DispatchTask>,
    },
}

impl Delivery {
    fn emit(&self, event: Event, emit: impl FnOnce(Event)) {
        // A line admitted here can finish even if a close is requested next.
        if matches!(event, Event::Closed { .. }) || !self.closing.load(Ordering::Acquire) {
            emit(event);
        }
    }

    fn channel_send(&self) -> MutexGuard<'_, ChannelSend> {
        self.channel_send
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
    }

    pub(crate) fn dispatch(
        self: &Arc<Self>,
        event: Event,
        schedule: impl FnOnce(DispatchTask),
        emit: impl FnOnce(Event) + Send + 'static,
    ) {
        let delivery = Arc::clone(self);
        if matches!(event, Event::Closed { .. }) {
            schedule(Box::new(move || {
                let mut send = delivery.channel_send();
                if let ChannelSend::Line { terminal } = &mut *send {
                    // A channel interceptor can reenter the event loop while
                    // a line is being sent. Defer the terminal event to it.
                    *terminal = Some(Box::new(move || emit(event)));
                    return;
                }
                drop(send);
                emit(event);
            }));
            return;
        }
        let (finished, receipt) = mpsc::channel();
        schedule(Box::new(move || {
            // This check and the channel call run on the same event loop as
            // Tauri close requests. No lock is held during the channel call.
            if !delivery.closing.load(Ordering::Acquire) {
                *delivery.channel_send() = ChannelSend::Line { terminal: None };
                emit(event);
                let send = std::mem::take(&mut *delivery.channel_send());
                if let ChannelSend::Line {
                    terminal: Some(terminal),
                } = send
                {
                    terminal();
                }
            }
            let _ = finished.send(());
        }));
        // Keep at most one line pending. Closing releases the supervisor to
        // drain stdout even if the event loop no longer runs the queued task.
        while !self.closing.load(Ordering::Acquire) {
            if receipt.recv_timeout(POLL_INTERVAL) != Err(mpsc::RecvTimeoutError::Timeout) {
                break;
            }
        }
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
        emit: impl Fn(&Arc<Delivery>, Event) + Send + 'static,
    ) -> Result<u32, CloseReason> {
        let (lines, receiver) = mpsc::channel();
        let delivery = Arc::new(Delivery::default());
        let id = self.0.next.fetch_add(1, Ordering::Relaxed);
        let connection = Connection {
            owner,
            lines,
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
        let connection = open
            .get(&id)
            .filter(|connection| connection.owner.webview == webview)
            .ok_or(NotConnected)?;
        connection.lines.send(line).map_err(|_| NotConnected)
    }

    /// Stops admitting output and requests stdin closure without waiting for
    /// callbacks. `byoa` then stops its runs and exits, and `Closed` follows.
    pub fn close(&self, webview: &str, id: u32) {
        let mut open = self.0.open();
        if let Some(connection) = open
            .get(&id)
            .filter(|connection| connection.owner.webview == webview)
        {
            connection.begin_close();
            open.remove(&id);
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
        self.0.open().retain(|_, connection| {
            if matches(connection) {
                connection.begin_close();
                return false;
            }
            true
        });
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
    use super::*;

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
                lines,
                delivery: Arc::clone(&delivery),
            },
        );
        delivery
    }

    #[test]
    fn close_before_callback_admission_discards_the_line() {
        let connections = Connections::default();
        let delivery = register_delivery(&connections, 0, "main");
        let (ready, buffered) = mpsc::channel();
        let (resume, admit) = mpsc::channel();
        let (sent, events) = mpsc::channel();
        let worker = thread::spawn(move || {
            let line = Event::Line {
                line: "buffered".into(),
            };
            ready.send(()).unwrap();
            admit.recv_timeout(Duration::from_secs(5)).unwrap();
            delivery.emit(line, |event| sent.send(event).unwrap());
        });
        buffered.recv_timeout(Duration::from_secs(5)).unwrap();
        connections.close("main", 0);
        resume.send(()).unwrap();
        worker.join().unwrap();
        assert_eq!(events.try_recv(), Err(mpsc::TryRecvError::Disconnected));
    }

    #[test]
    fn tauri_close_replies_after_the_event_loop_orders_it_with_the_channel_send() {
        use std::{
            future::Future,
            pin::pin,
            task::{Context, Waker},
        };

        let connections = Connections::default();
        let delivery = register_delivery(&connections, 0, "main");
        let plugin = crate::PluginConnections(connections);
        let (queued, tasks) = mpsc::channel();
        let (before_send, entering_send) = mpsc::channel();
        let (close_queued, close_pending) = mpsc::channel();
        let (sent, events) = mpsc::channel();

        let close_queue = queued.clone();
        let closer = thread::spawn(move || {
            entering_send.recv_timeout(Duration::from_secs(5)).unwrap();
            let mut close = pin!(plugin.close_on_main_thread("main".into(), 0, |task| {
                close_queue.send(task).unwrap();
                Ok(())
            }));
            let mut context = Context::from_waker(Waker::noop());
            assert!(close.as_mut().poll(&mut context).is_pending());
            close_queued.send(()).unwrap();
            tauri::async_runtime::block_on(close).unwrap();
        });
        let worker = thread::spawn(move || {
            delivery.dispatch(
                Event::Line {
                    line: "first".into(),
                },
                |task| queued.send(task).unwrap(),
                move |event| {
                    // Pause the fake send after the plugin has admitted it.
                    before_send.send(()).unwrap();
                    close_pending.recv_timeout(Duration::from_secs(5)).unwrap();
                    sent.send(event).unwrap();
                },
            );
        });
        let line = tasks.recv_timeout(Duration::from_secs(5)).unwrap();
        line();
        let close = tasks.recv_timeout(Duration::from_secs(5)).unwrap();
        close();
        closer.join().unwrap();
        worker.join().unwrap();
        assert_eq!(
            events.into_iter().collect::<Vec<_>>(),
            [Event::Line {
                line: "first".into()
            }]
        );
    }

    #[test]
    fn reentrant_terminal_dispatch_follows_an_admitted_channel_send() {
        let connections = Connections::default();
        let delivery = register_delivery(&connections, 0, "main");
        let (queued, tasks) = mpsc::channel();
        let tasks = Arc::new(Mutex::new(tasks));
        let nested_tasks = Arc::clone(&tasks);
        let (sent, events) = mpsc::channel();
        let line = Event::Line {
            line: "line".into(),
        };
        let closed = Event::Closed {
            reason: CloseReason::Closed,
        };
        let first = line.clone();
        let terminal = closed.clone();
        let supervisor = thread::spawn(move || {
            let sent_line = sent.clone();
            delivery.dispatch(
                first,
                |task| queued.send(task).unwrap(),
                move |event| {
                    connections.close("main", 0);
                    // Model an interceptor that runs a nested event loop.
                    let finish = nested_tasks
                        .lock()
                        .unwrap()
                        .recv_timeout(Duration::from_secs(5))
                        .unwrap();
                    finish();
                    sent_line.send(event).unwrap();
                },
            );
            delivery.dispatch(
                terminal,
                |task| queued.send(task).unwrap(),
                move |event| sent.send(event).unwrap(),
            );
        });

        let task = tasks
            .lock()
            .unwrap()
            .recv_timeout(Duration::from_secs(5))
            .unwrap();
        task();
        supervisor.join().unwrap();
        assert_eq!(events.into_iter().collect::<Vec<_>>(), [line, closed]);
    }

    #[test]
    fn closes_a_queued_delivery_while_another_connection_is_in_its_callback() {
        let connections = Connections::default();
        let paused = register_delivery(&connections, 0, "paused");
        let delivery = register_delivery(&connections, 1, "queued");
        let (entered, ready) = mpsc::channel();
        let (release, resume) = mpsc::channel();
        let callback = thread::spawn(move || {
            paused.emit(
                Event::Line {
                    line: "pause".into(),
                },
                |_| {
                    entered.send(()).unwrap();
                    resume.recv_timeout(Duration::from_secs(10)).unwrap();
                },
            );
        });
        ready.recv_timeout(Duration::from_secs(5)).unwrap();

        let (queued, tasks) = mpsc::channel();
        let (sent, events) = mpsc::channel();
        let closed = Event::Closed {
            reason: CloseReason::Closed,
        };
        let terminal = closed.clone();
        let worker = thread::spawn(move || {
            for event in [
                Event::Line {
                    line: "queued".into(),
                },
                terminal,
            ] {
                let sent = sent.clone();
                delivery.dispatch(
                    event,
                    |task| queued.send(task).unwrap(),
                    move |event| sent.send(event).unwrap(),
                );
            }
        });

        let line = tasks.recv_timeout(Duration::from_secs(5)).unwrap();
        let plugin = crate::PluginConnections(connections);
        let (queued_close, close_tasks) = mpsc::channel();
        let (finished, done) = mpsc::channel();
        let closer = thread::spawn(move || {
            let result = tauri::async_runtime::block_on(plugin.close_on_main_thread(
                "queued".into(),
                1,
                |task| queued_close.send(task).map_err(|_| NotConnected),
            ));
            let _ = finished.send(result);
        });
        let close = close_tasks.recv_timeout(Duration::from_secs(5)).unwrap();
        close();
        done.recv_timeout(Duration::from_secs(5)).unwrap().unwrap();
        // The supervisor can move on while the dispatcher still holds the line
        // and the other callback is still in flight.
        let terminal = tasks.recv_timeout(Duration::from_secs(5)).unwrap();
        line();
        terminal();
        worker.join().unwrap();
        assert_eq!(events.into_iter().collect::<Vec<_>>(), [closed]);
        closer.join().unwrap();
        release.send(()).unwrap();
        callback.join().unwrap();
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
