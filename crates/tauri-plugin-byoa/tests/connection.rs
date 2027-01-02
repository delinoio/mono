// SPDX-License-Identifier: Apache-2.0

//! Starts real processes. With `serve` as its first argument, this binary acts
//! as the `byoa` command and echoes each line. The line `log` also writes to
//! its stderr.

use std::{
    env,
    io::{self, BufRead, Write},
    path::PathBuf,
    process,
    sync::{
        Arc, Barrier,
        mpsc::{self, Receiver, Sender},
    },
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
    reports_an_unexpected_exit();
    separates_owners();
    closes_all_without_passing_more_lines();
    closes_from_the_line_callback();
    close_does_not_wait_for_a_streaming_callback();
    callbacks_can_close_each_other();
    does_not_start_for_an_ended_webview();
    reports_a_missing_command();
    forwards_the_log_past_invalid_utf8();
    println!("test result: ok. 10 passed");
}

fn fake_byoa(arguments: &[String]) -> ! {
    let mut stdout = io::stdout();
    writeln!(stdout, "{}", arguments.join(" ")).unwrap();
    for line in io::stdin().lock().lines() {
        let line = line.unwrap();
        if line == "exit" {
            writeln!(stdout, "before exit").unwrap();
            process::exit(3);
        }
        if line == "stream" {
            for _ in 0..256 {
                writeln!(stdout, "stream").unwrap();
            }
            continue;
        }
        if line == "log" {
            // The middle line is not valid UTF-8. A closed pipe ends this
            // process before the echo.
            io::stderr().write_all(b"first\n\xff\xfe\nthird\n").unwrap();
        }
        writeln!(stdout, "{line}").unwrap();
    }
    // The plugin has already closed stdin when this line is written.
    writeln!(stdout, "after EOF").unwrap();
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

fn reports_an_unexpected_exit() {
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    connections.send("main", id, "exit".into()).unwrap();
    assert_eq!(next(&events), line("before exit"));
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
    connections.send("first", first, "echo".into()).unwrap();
    assert_eq!(next(&first_events), line("echo"));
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

fn closes_all_without_passing_more_lines() {
    let connections = Connections::default();
    let (_, events) = connect(&connections, "main");
    connections.close_all();
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

fn closes_from_the_line_callback() {
    let connections = Connections::default();
    let callback = connections.clone();
    let (sender, events) = mpsc::channel();
    connections
        .connect(owner("main"), policy, move |event| {
            if matches!(event, Event::Line { .. }) {
                callback.close_webview("main");
            }
            sender.send(event).unwrap();
        })
        .unwrap();
    assert_eq!(next(&events), line("serve --stdio"));
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

fn close_does_not_wait_for_a_streaming_callback() {
    for close in [
        (|c, _| c.close_webview("main")) as fn(&Connections, u32),
        |c, _| c.close_window("window"),
        |c, _| c.close_all(),
        |c, id| c.close("main", id),
    ] {
        let connections = Connections::default();
        let (sender, events) = mpsc::channel();
        let (resume, wait) = mpsc::channel();
        let id = connections
            .connect(owner("main"), policy, move |event| {
                let streaming = event == line("stream");
                sender.send(event).unwrap();
                if streaming {
                    // A webview send may need the main thread to resume.
                    wait.recv_timeout(Duration::from_secs(30)).unwrap();
                }
            })
            .unwrap();
        assert_eq!(next(&events), line("serve --stdio"));
        connections.send("main", id, "stream".into()).unwrap();
        assert_eq!(next(&events), line("stream"));

        let (done, close_returned) = mpsc::channel();
        let other = connections.clone();
        thread::spawn(move || {
            close(&other, id);
            done.send(()).unwrap();
        });
        close_returned
            .recv_timeout(Duration::from_secs(5))
            .expect("close waited for the line callback");
        assert_eq!(
            connections.send("main", id, "late".into()),
            Err(NotConnected)
        );
        resume.send(()).unwrap();
        assert_eq!(next(&events), closed(CloseReason::Closed));
    }
}

fn callbacks_can_close_each_other() {
    let connections = Connections::default();
    let ready = Arc::new(Barrier::new(2));
    let start = |webview, other: &'static str| {
        let callback = connections.clone();
        let ready = Arc::clone(&ready);
        let (sender, events) = mpsc::channel();
        connections
            .connect(owner(webview), policy, move |event| {
                if matches!(event, Event::Line { .. }) {
                    ready.wait();
                    callback.close_webview(other);
                }
                sender.send(event).unwrap();
            })
            .unwrap();
        events
    };
    let first = start("first", "second");
    let second = start("second", "first");
    for events in [first, second] {
        assert_eq!(next(&events), line("serve --stdio"));
        assert_eq!(next(&events), closed(CloseReason::Closed));
    }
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
