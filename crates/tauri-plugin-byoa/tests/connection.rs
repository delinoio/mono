// SPDX-License-Identifier: Apache-2.0

//! Starts real processes. With `serve` as its first argument, this binary acts
//! as the `byoa` command and echoes each line. The line `log` also writes to
//! its stderr.

use std::{
    env,
    io::{self, BufRead, Write},
    path::PathBuf,
    process,
    sync::mpsc::{self, Receiver, Sender},
    thread,
    time::Duration,
};

use tauri_plugin_byoa::{CloseReason, Connections, Event, NotConnected, Owner, Policy};
use tracing::{
    Metadata, Subscriber,
    field::{Field, Visit},
    span,
};

fn main() {
    let arguments: Vec<String> = env::args().skip(1).collect();
    if arguments.first().is_some_and(|name| name == "serve") {
        fake_byoa(&arguments);
    }
    // `cargo test -- --list` asks for the tests of each binary.
    if arguments.iter().any(|argument| argument == "--list") {
        return;
    }
    passes_lines_in_order_and_closes();
    stops_passing_lines_after_close();
    closes_from_the_emit_callback();
    closes_while_emit_waits_for_the_close_caller();
    concurrent_closes_share_the_gate();
    duplicate_closes_are_ignored();
    reports_an_unexpected_exit();
    separates_owners();
    does_not_start_for_an_ended_webview();
    reports_a_missing_command();
    forwards_the_log_past_invalid_utf8();
    println!("test result: ok. 11 passed");
}

fn fake_byoa(arguments: &[String]) -> ! {
    let mut stdout = io::stdout();
    writeln!(stdout, "{}", arguments.join(" ")).unwrap();
    for line in io::stdin().lock().lines() {
        let line = line.unwrap();
        if line == "exit" {
            writeln!(stdout, "last").unwrap();
            process::exit(3);
        }
        if line == "log" {
            // The middle line is not valid UTF-8. A closed pipe ends this
            // process before the echo.
            io::stderr().write_all(b"first\n\xff\xfe\nthird\n").unwrap();
        }
        writeln!(stdout, "{line}").unwrap();
    }
    // After its stdin closes, byoa can write more output before it ends.
    writeln!(stdout, "after close").unwrap();
    process::exit(0);
}

fn policy() -> Policy {
    Policy::new().command_path(env::current_exe().unwrap())
}

/// The owner of a webview in the window "window".
fn owner(webview: &str) -> Owner {
    Owner {
        webview: webview.into(),
        window: "window".into(),
    }
}

fn connect(connections: &Connections, webview: &str) -> (u32, Receiver<Event>) {
    let (sender, receiver) = mpsc::channel();
    let id = connections
        .connect(owner(webview), policy, move |event| {
            let _ = sender.send(event);
        })
        .unwrap();
    assert_eq!(next(&receiver), line("serve --stdio"));
    (id, receiver)
}

fn next(events: &Receiver<Event>) -> Event {
    events.recv_timeout(Duration::from_secs(30)).unwrap()
}

fn line(text: &str) -> Event {
    Event::Line { line: text.into() }
}

fn closed(reason: CloseReason) -> Event {
    Event::Closed { reason }
}

fn passes_lines_in_order_and_closes() {
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    let large = "x".repeat(4 << 20);
    for text in ["one", &large, "zwei \u{e4}"] {
        connections.send("main", id, text.to_owned()).unwrap();
    }
    assert_eq!(next(&events), line("one"));
    assert_eq!(next(&events), line(&large));
    assert_eq!(next(&events), line("zwei \u{e4}"));
    assert_eq!(
        connections.send("main", id, "a\nb".into()),
        Err(NotConnected)
    );
    connections.close("main", id);
    assert_eq!(next(&events), closed(CloseReason::Closed));
    assert_eq!(
        connections.send("main", id, "late".into()),
        Err(NotConnected)
    );
}

fn stops_passing_lines_after_close() {
    type Close = fn(&Connections, u32);
    let closers: [(&str, Close); 4] = [
        ("close", |connections, id| connections.close("main", id)),
        ("close_webview", |connections, _| {
            connections.close_webview("main");
        }),
        ("close_window", |connections, _| {
            connections.close_window("window");
        }),
        ("close_all", |connections, _| connections.close_all()),
    ];
    for (name, close) in closers {
        let connections = Connections::default();
        let (id, events) = connect(&connections, "main");
        connections.send("main", id, "one".into()).unwrap();
        assert_eq!(next(&events), line("one"), "{name}");
        close(&connections, id);
        assert_eq!(next(&events), closed(CloseReason::Closed), "{name}");
    }
}

/// A close from inside the emit callback must not wait for that callback.
fn closes_from_the_emit_callback() {
    let connections = Connections::default();
    let (events_tx, events) = mpsc::channel();
    let closer = connections.clone();
    let id = connections
        .connect(owner("main"), policy, move |event| {
            if event == line("block") {
                closer.close_webview("main");
            }
            let _ = events_tx.send(event);
        })
        .unwrap();
    assert_eq!(next(&events), line("serve --stdio"));
    connections.send("main", id, "block".into()).unwrap();
    assert_eq!(next(&events), line("block"));
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

/// Closing while an emit waits on the closer must return without waiting for
/// the emit callback to finish.
fn closes_while_emit_waits_for_the_close_caller() {
    let connections = Connections::default();
    let (events_tx, events) = mpsc::channel();
    let (entered_tx, entered) = mpsc::channel();
    let (release_tx, release) = mpsc::channel::<()>();
    let id = connections
        .connect(owner("main"), policy, move |event| {
            if event == line("block") {
                entered_tx.send(()).unwrap();
                release.recv_timeout(Duration::from_secs(30)).unwrap();
            }
            let _ = events_tx.send(event);
        })
        .unwrap();
    assert_eq!(next(&events), line("serve --stdio"));
    connections.send("main", id, "block".into()).unwrap();
    entered.recv_timeout(Duration::from_secs(30)).unwrap();
    // The caller is the thread that the emit waits for. Close must return
    // before the emit resumes.
    connections.close_webview("main");
    release_tx.send(()).unwrap();
    assert_eq!(next(&events), line("block"));
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

/// Concurrent closes share the same gate and return without waiting for the
/// emit that is in progress.
fn concurrent_closes_share_the_gate() {
    let connections = Connections::default();
    let (events_tx, events) = mpsc::channel();
    let (entered_tx, entered) = mpsc::channel();
    let (release_tx, release) = mpsc::channel::<()>();
    let id = connections
        .connect(owner("main"), policy, move |event| {
            if event == line("block") {
                entered_tx.send(()).unwrap();
                release.recv_timeout(Duration::from_secs(30)).unwrap();
            }
            let _ = events_tx.send(event);
        })
        .unwrap();
    assert_eq!(next(&events), line("serve --stdio"));
    connections.send("main", id, "block".into()).unwrap();
    entered.recv_timeout(Duration::from_secs(30)).unwrap();
    let (done_tx, done) = mpsc::channel();
    let first = {
        let connections = connections.clone();
        let done_tx = done_tx.clone();
        thread::spawn(move || {
            connections.close("main", id);
            let _ = done_tx.send(());
        })
    };
    let second = {
        let connections = connections.clone();
        thread::spawn(move || {
            connections.close_webview("main");
            let _ = done_tx.send(());
        })
    };
    done.recv_timeout(Duration::from_secs(30)).unwrap();
    done.recv_timeout(Duration::from_secs(30)).unwrap();
    first.join().unwrap();
    second.join().unwrap();
    release_tx.send(()).unwrap();
    assert_eq!(next(&events), line("block"));
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

/// A second close on an open or ended connection has no effect.
fn duplicate_closes_are_ignored() {
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    connections.send("main", id, "one".into()).unwrap();
    assert_eq!(next(&events), line("one"));
    connections.close("main", id);
    connections.close("main", id);
    connections.close_webview("main");
    assert_eq!(next(&events), closed(CloseReason::Closed));
    connections.close("main", id);
    connections.close_webview("main");
    assert!(events.try_recv().is_err());
}

fn reports_an_unexpected_exit() {
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    connections.send("main", id, "exit".into()).unwrap();
    assert_eq!(next(&events), line("last"));
    assert_eq!(next(&events), closed(CloseReason::UnexpectedExit));
    assert_eq!(
        connections.send("main", id, "late".into()),
        Err(NotConnected)
    );
}

fn separates_owners() {
    let connections = Connections::default();
    let (first, first_events) = connect(&connections, "first");
    let (second, second_events) = connect(&connections, "second");
    assert_eq!(
        connections.send("second", first, "x".into()),
        Err(NotConnected)
    );
    connections.close("second", first);
    connections.close_webview("first");
    assert_eq!(next(&first_events), closed(CloseReason::Closed));
    connections
        .send("second", second, "still open".into())
        .unwrap();
    assert_eq!(next(&second_events), line("still open"));
    connections.close_window("other");
    connections.send("second", second, "open".into()).unwrap();
    assert_eq!(next(&second_events), line("open"));
    connections.close_window("window");
    assert_eq!(next(&second_events), closed(CloseReason::Closed));
}

/// The page can reload while the application still finds its policy.
fn does_not_start_for_an_ended_webview() {
    let connections = Connections::default();
    for close in [
        (|c| c.close_webview("main")) as fn(&Connections),
        |c| c.close_window("window"),
        Connections::close_all,
    ] {
        let late_policy = || {
            close(&connections);
            policy()
        };
        let result = connections.connect(owner("main"), late_policy, |_| {});
        assert_eq!(result, Err(CloseReason::Closed));
    }
}

fn reports_a_missing_command() {
    let policy = Policy::new().command_path(PathBuf::from("/missing/byoa"));
    let result = Connections::default().connect(owner("main"), || policy, |_| {});
    assert_eq!(result, Err(CloseReason::CommandNotFound));
}

/// Sends the message of each `tracing` event to a channel.
struct Messages(Sender<String>);

impl Visit for Messages {
    fn record_debug(&mut self, field: &Field, value: &dyn std::fmt::Debug) {
        if field.name() == "message" {
            let _ = self.0.send(format!("{value:?}"));
        }
    }
}

impl Subscriber for Messages {
    fn enabled(&self, _: &Metadata<'_>) -> bool {
        true
    }

    fn event(&self, event: &tracing::Event<'_>) {
        event.record(&mut Messages(self.0.clone()));
    }

    // The crate has no spans.
    fn new_span(&self, _: &span::Attributes<'_>) -> span::Id {
        span::Id::from_u64(1)
    }

    fn record(&self, _: &span::Id, _: &span::Record<'_>) {}

    fn record_follows_from(&self, _: &span::Id, _: &span::Id) {}

    fn enter(&self, _: &span::Id) {}

    fn exit(&self, _: &span::Id) {}
}

fn forwards_the_log_past_invalid_utf8() {
    let (sender, log) = mpsc::channel();
    tracing::subscriber::set_global_default(Messages(sender)).unwrap();
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    // The second write succeeds only when the pipe stays open.
    for _ in 0..2 {
        connections.send("main", id, "log".into()).unwrap();
        assert_eq!(next(&events), line("log"));
        for expected in ["first", "\u{fffd}\u{fffd}", "third"] {
            while log.recv_timeout(Duration::from_secs(30)).unwrap() != expected {}
        }
    }
    connections.close("main", id);
    assert_eq!(next(&events), closed(CloseReason::Closed));
}
