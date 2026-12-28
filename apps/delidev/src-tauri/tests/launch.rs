// SPDX-License-Identifier: Apache-2.0

//! Starts the app executable with an `argv[0]` that is not valid UTF-8.
//!
//! The tests do not need a display or a working Chromium sandbox: they read
//! only the output that the app writes before CEF starts, and then stop it.
#![cfg(target_os = "linux")]

use std::{
    ffi::OsStr,
    io::{BufRead, BufReader},
    os::unix::{ffi::OsStrExt, process::CommandExt},
    path::PathBuf,
    process::{Child, Command, Stdio},
    sync::mpsc::{self, Receiver},
    thread,
    time::{Duration, Instant},
};

const NON_UTF8_ARGV0: &[u8] = b"delidev-\xff";
/// The CEF distribution that the app was linked with. See `build.rs`.
const CEF_DIR: &str = env!("DELIDEV_CEF_DIR");
const RESTART_EVENT: &str = "restarting with a UTF-8 argv[0]";
const STARTUP_EVENT: &str = "starting delidev";

/// A started app with its stderr lines. Dropping it stops the app.
struct App {
    child: Child,
    lines: Receiver<String>,
    home: PathBuf,
}

impl App {
    fn start(name: &str, args: &[&str]) -> Self {
        let home = PathBuf::from(env!("CARGO_TARGET_TMPDIR")).join(name);
        std::fs::create_dir_all(&home).unwrap();
        // Keep the search path that Cargo set for the test, without empty
        // entries: the loader reads one as the current directory.
        let inherited = std::env::var_os("LD_LIBRARY_PATH").unwrap_or_default();
        let inherited =
            std::env::split_paths(&inherited).filter(|path| !path.as_os_str().is_empty());
        let library_path =
            std::env::join_paths(std::iter::once(PathBuf::from(CEF_DIR)).chain(inherited)).unwrap();
        let mut child = Command::new(env!("CARGO_BIN_EXE_delidev"))
            .arg0(OsStr::from_bytes(NON_UTF8_ARGV0))
            .args(args)
            .env("LD_LIBRARY_PATH", library_path)
            .env("HOME", &home)
            .env("XDG_CACHE_HOME", home.join("cache"))
            .env("XDG_CONFIG_HOME", home.join("config"))
            .env("XDG_DATA_HOME", home.join("data"))
            .env("DELIDEV_LOG", "info")
            .env("NO_COLOR", "1")
            // No window opens on the desktop of a developer.
            .env_remove("DISPLAY")
            .env_remove("WAYLAND_DISPLAY")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .spawn()
            .unwrap();
        let stderr = BufReader::new(child.stderr.take().unwrap());
        let (sender, lines) = mpsc::channel();
        thread::spawn(move || {
            for line in stderr.split(b'\n') {
                let Ok(line) = line else { break };
                if sender
                    .send(String::from_utf8_lossy(&line).into_owned())
                    .is_err()
                {
                    break;
                }
            }
        });
        Self { child, lines, home }
    }

    /// Collects the output until a line contains `last`, the output ends or the
    /// time is over.
    fn output_until(&self, last: Option<&str>, limit: Duration) -> String {
        let deadline = Instant::now() + limit;
        let mut output = String::new();
        while let Ok(line) = self
            .lines
            .recv_timeout(deadline.saturating_duration_since(Instant::now()))
        {
            output.push_str(&line);
            output.push('\n');
            if last.is_some_and(|last| line.contains(last)) {
                break;
            }
        }
        output
    }
}

impl Drop for App {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = std::fs::remove_dir_all(&self.home);
    }
}

#[test]
fn browser_process_starts_with_a_non_utf8_argv0() {
    let app = App::start("launch-browser", &[]);

    let output = app.output_until(Some(STARTUP_EVENT), Duration::from_secs(60));

    assert!(output.contains(RESTART_EVENT), "{output}");
    // This event proves that the restarted `argv[0]` is valid UTF-8: the CEF
    // entry point reads the arguments with `std::env::args`, which panics on
    // any other value, before `run` logs it.
    assert!(output.contains(STARTUP_EVENT), "{output}");
    // The same process continues with the name `delidev`. Without a display the
    // app can exit right after the startup event, and the command line of an
    // exited process that is not yet reaped is empty.
    let cmdline = std::fs::read(format!("/proc/{}/cmdline", app.child.id())).unwrap();
    if !cmdline.is_empty() {
        assert_eq!(
            cmdline.split(|byte| *byte == 0).next(),
            Some(&b"delidev"[..])
        );
    }
}

#[test]
fn helper_process_starts_with_a_non_utf8_argv0() {
    let app = App::start("launch-helper", &["--type=renderer"]);

    let mut output = app.output_until(Some(RESTART_EVENT), Duration::from_secs(60));
    // A renderer without a browser process has no success signal, so give a
    // panic or a second app start some time to show.
    output.push_str(&app.output_until(None, Duration::from_secs(5)));

    assert!(output.contains(RESTART_EVENT), "{output}");
    assert!(!output.contains("panicked"), "{output}");
    assert!(!output.contains(STARTUP_EVENT), "{output}");
}
