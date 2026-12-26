// SPDX-License-Identifier: Apache-2.0

//! Starts real processes. With `serve` as its first argument, this binary acts
//! as the `byoa` command and echoes each line.

use std::{
    env,
    io::{self, BufRead, Write},
    path::PathBuf,
    process,
    sync::mpsc::{self, Receiver},
    time::Duration,
};

use tauri_plugin_byoa::{CloseReason, Connections, Event, NotConnected, Owner, Policy};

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
    does_not_start_for_an_ended_webview();
    reports_a_missing_command();
    println!("test result: ok. 5 passed");
}

fn fake_byoa(arguments: &[String]) -> ! {
    let mut stdout = io::stdout();
    writeln!(stdout, "{}", arguments.join(" ")).unwrap();
    for line in io::stdin().lock().lines() {
        let line = line.unwrap();
        if line == "exit" {
            process::exit(3);
        }
        writeln!(stdout, "{line}").unwrap();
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
