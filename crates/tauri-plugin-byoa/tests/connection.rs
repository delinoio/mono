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
    let (sender, log) = mpsc::channel();
    tracing::subscriber::set_global_default(Messages(sender)).unwrap();
    passes_lines_in_order_and_closes();
    reports_an_unexpected_exit();
    drains_output_without_delivering_it_after_close(&log);
    close_returns_while_a_callback_waits_for_the_application(&log);
    another_connection_delivers_and_closes_while_a_callback_waits();
    can_close_from_a_line_callback();
    callbacks_can_close_each_others_connections();
    separates_owners();
    does_not_start_for_an_ended_webview();
    reports_a_missing_command();
    forwards_the_log_past_invalid_utf8(&log);
    println!("test result: ok. 11 passed");
}

fn fake_byoa(arguments: &[String]) -> ! {
    let mut stdout = io::stdout();
    let mut write_on_close = false;
    writeln!(stdout, "{}", arguments.join(" ")).unwrap();
    for line in io::stdin().lock().lines() {
        let line = line.unwrap();
        if line == "exit" {
            write!(stdout, "  last one \nlast two \u{e4}\nlast three").unwrap();
            stdout.flush().unwrap();
            process::exit(3);
        }
        if line == "write on close" {
            write_on_close = true;
        }
        if line == "log" {
            // The middle line is not valid UTF-8. A closed pipe ends this
            // process before the echo.
            io::stderr().write_all(b"first\n\xff\xfe\nthird\n").unwrap();
        }
        writeln!(stdout, "{line}").unwrap();
    }
    if write_on_close {
        // Write more than a pipe can hold and report that the whole write
        // succeeded.
        let text = "x".repeat(4096);
        for _ in 0..1024 {
            writeln!(stdout, "{text}").unwrap();
        }
        eprintln!("finished writing after EOF");
    }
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
    for text in ["  last one ", "last two \u{e4}", "last three"] {
        assert_eq!(next(&events), line(text));
    }
    assert_eq!(next(&events), closed(CloseReason::UnexpectedExit));
    assert_eq!(
        connections.send("main", id, "late".into()),
        Err(NotConnected)
    );
}

const CLOSE_MODES: [fn(&Connections, u32); 4] = [
    |c, id| c.close("main", id),
    |c, _| c.close_webview("main"),
    |c, _| c.close_window("window"),
    |c, _| c.close_all(),
];

fn drains_output_without_delivering_it_after_close(log: &Receiver<String>) {
    for close in CLOSE_MODES {
        let connections = Connections::default();
        let (id, events) = connect(&connections, "main");
        connections
            .send("main", id, "write on close".into())
            .unwrap();
        assert_eq!(next(&events), line("write on close"));

        close(&connections, id);

        assert_eq!(next(&events), closed(CloseReason::Closed));
        expect_log(log, "finished writing after EOF");
    }
}

fn close_returns_while_a_callback_waits_for_the_application(log: &Receiver<String>) {
    for close in CLOSE_MODES {
        let connections = Connections::default();
        let (sender, events) = mpsc::channel();
        let (entered, ready) = mpsc::channel();
        let (release, resume) = mpsc::channel();
        let id = connections
            .connect(owner("main"), policy, move |event| {
                if event == line("pause delivery") {
                    entered.send(()).unwrap();
                    resume.recv_timeout(Duration::from_secs(10)).unwrap();
                }
                let _ = sender.send(event);
            })
            .unwrap();
        assert_eq!(next(&events), line("serve --stdio"));
        connections
            .send("main", id, "write on close".into())
            .unwrap();
        assert_eq!(next(&events), line("write on close"));
        connections
            .send("main", id, "pause delivery".into())
            .unwrap();
        ready.recv_timeout(Duration::from_secs(5)).unwrap();

        let (finished, done) = mpsc::channel();
        let (drained, proceed) = mpsc::channel();
        let application = thread::spawn(move || {
            close(&connections, id);
            close(&connections, id);
            let _ = finished.send(());
            if proceed.recv_timeout(Duration::from_secs(5)).is_ok() {
                release.send(()).unwrap();
            }
        });
        done.recv_timeout(Duration::from_secs(5))
            .expect("close must return while the callback waits on the application thread");
        expect_log(log, "finished writing after EOF");
        assert_eq!(events.try_recv(), Err(mpsc::TryRecvError::Empty));
        drained.send(()).unwrap();
        application.join().unwrap();
        assert_eq!(next(&events), line("pause delivery"));
        assert_eq!(next(&events), closed(CloseReason::Closed));
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)),
            Err(mpsc::RecvTimeoutError::Disconnected)
        );
    }
}

fn can_close_from_a_line_callback() {
    let connections = Connections::default();
    let closing = connections.clone();
    let (sender, events) = mpsc::channel();
    let id = connections
        .connect(owner("main"), policy, move |event| {
            if event == line("close from callback") {
                closing.close_all();
            }
            sender.send(event).unwrap();
        })
        .unwrap();
    assert_eq!(next(&events), line("serve --stdio"));
    connections
        .send("main", id, "close from callback".into())
        .unwrap();
    assert_eq!(next(&events), line("close from callback"));
    assert_eq!(next(&events), closed(CloseReason::Closed));
}

fn another_connection_delivers_and_closes_while_a_callback_waits() {
    let connections = Connections::default();
    let (sender, paused_events) = mpsc::channel();
    let (entered, ready) = mpsc::channel();
    let (release, resume) = mpsc::channel();
    let paused = connections
        .connect(owner("paused"), policy, move |event| {
            if event == line("pause delivery") {
                entered.send(()).unwrap();
                resume.recv_timeout(Duration::from_secs(10)).unwrap();
            }
            let _ = sender.send(event);
        })
        .unwrap();
    assert_eq!(next(&paused_events), line("serve --stdio"));
    let (other, other_events) = connect(&connections, "other");
    connections
        .send("paused", paused, "pause delivery".into())
        .unwrap();
    ready.recv_timeout(Duration::from_secs(5)).unwrap();

    connections
        .send("other", other, "still open".into())
        .unwrap();
    assert_eq!(
        other_events.recv_timeout(Duration::from_secs(5)).unwrap(),
        line("still open")
    );
    let closing = connections.clone();
    let (closed_other, done) = mpsc::channel();
    let closer = thread::spawn(move || {
        closing.close("other", other);
        let _ = closed_other.send(());
    });
    done.recv_timeout(Duration::from_secs(5)).unwrap();
    assert_eq!(next(&other_events), closed(CloseReason::Closed));
    closer.join().unwrap();

    release.send(()).unwrap();
    assert_eq!(next(&paused_events), line("pause delivery"));
    connections.close("paused", paused);
    assert_eq!(next(&paused_events), closed(CloseReason::Closed));
}

fn callbacks_can_close_each_others_connections() {
    let connections = Connections::default();
    let (entered, ready) = mpsc::channel();
    let callbacks = [("first", "second"), ("second", "first")].map(|(me, other)| {
        let closing = connections.clone();
        let entered = entered.clone();
        let (sender, events) = mpsc::channel();
        let (release, resume) = mpsc::channel();
        let id = connections
            .connect(owner(me), policy, move |event| {
                if event == line("close other") {
                    entered.send(()).unwrap();
                    resume.recv_timeout(Duration::from_secs(5)).unwrap();
                    closing.close_webview(other);
                }
                let _ = sender.send(event);
            })
            .unwrap();
        assert_eq!(next(&events), line("serve --stdio"));
        (me, id, release, events)
    });

    for (me, id, _, _) in &callbacks {
        connections.send(me, *id, "close other".into()).unwrap();
    }
    for _ in &callbacks {
        ready.recv_timeout(Duration::from_secs(5)).unwrap();
    }
    for (_, _, release, _) in &callbacks {
        release.send(()).unwrap();
    }
    for (_, _, _, events) in callbacks {
        assert_eq!(
            events.recv_timeout(Duration::from_secs(5)).unwrap(),
            line("close other")
        );
        assert_eq!(next(&events), closed(CloseReason::Closed));
    }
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

fn expect_log(log: &Receiver<String>, expected: &str) {
    while log.recv_timeout(Duration::from_secs(30)).unwrap() != expected {}
}

fn forwards_the_log_past_invalid_utf8(log: &Receiver<String>) {
    let connections = Connections::default();
    let (id, events) = connect(&connections, "main");
    // The second write succeeds only when the pipe stays open.
    for _ in 0..2 {
        connections.send("main", id, "log".into()).unwrap();
        assert_eq!(next(&events), line("log"));
        for expected in ["first", "\u{fffd}\u{fffd}", "third"] {
            expect_log(log, expected);
        }
    }
    connections.close("main", id);
    assert_eq!(next(&events), closed(CloseReason::Closed));
}
