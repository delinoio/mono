// SPDX-License-Identifier: Apache-2.0

use std::{
    fs::{self, File, OpenOptions},
    io::{self, Write},
    path::{Path, PathBuf},
    sync::{Arc, Mutex, PoisonError},
};

use tracing_subscriber::{
    EnvFilter, filter::LevelFilter, fmt::MakeWriter, layer::SubscriberExt, util::SubscriberInitExt,
};

/// Environment variable that holds the `tracing` filter directives.
const LOG_FILTER_ENV: &str = "DELIDEV_LOG";
/// Filter used when `DELIDEV_LOG` is unset, empty or invalid.
const DEFAULT_LOG_FILTER: &str = "info";

/// Builds the event filter from the raw `DELIDEV_LOG` value.
///
/// A value without directives (empty, or only separators such as `,`) selects
/// the `info` level. Without the default directive, `tracing-subscriber`
/// parses such a value into a filter that drops every event. A value that is
/// not valid, and an unset or non-Unicode variable (`None`), also select
/// `info`.
fn log_filter(value: Option<&str>) -> EnvFilter {
    value
        .and_then(|directives| {
            EnvFilter::builder()
                .with_default_directive(LevelFilter::INFO.into())
                .parse(directives)
                .ok()
        })
        .unwrap_or_else(|| EnvFilter::new(DEFAULT_LOG_FILTER))
}

/// Identifier from `tauri.conf.json`. Tauri's `app_log_dir` on Windows is
/// `%LOCALAPPDATA%\<identifier>\logs`, and the identifier is needed before the
/// Tauri `Builder` exists, so it is repeated here. Keep both in sync.
const APP_IDENTIFIER: &str = "io.delino.delidev";
/// Name of the active log file.
const LOG_FILE_NAME: &str = "delidev.log";
/// Size at which the active log file rotates at the next start.
const MAX_LOG_FILE_BYTES: u64 = 1024 * 1024;
/// Number of rotated files kept next to the active file
/// (`delidev.log.1` is the newest). Retained history is therefore bounded by
/// `(ROTATED_LOG_FILES + 1)` files of roughly `MAX_LOG_FILE_BYTES` each.
const ROTATED_LOG_FILES: u32 = 2;

/// Where the file sink writes, derived from `%LOCALAPPDATA%`.
///
/// Returns `None` when the value is unset or empty.
// Only the Windows entry point calls this; tests cover it on every platform.
#[cfg_attr(not(windows), allow(dead_code))]
fn log_dir(local_app_data: Option<std::ffi::OsString>) -> Option<PathBuf> {
    local_app_data
        .filter(|value| !value.is_empty())
        .map(|base| PathBuf::from(base).join(APP_IDENTIFIER).join("logs"))
}

/// Path of the `index`-th rotated file, where index 0 is the active file.
fn log_file_path(dir: &Path, index: u32) -> PathBuf {
    if index == 0 {
        dir.join(LOG_FILE_NAME)
    } else {
        dir.join(format!("{LOG_FILE_NAME}.{index}"))
    }
}

/// Shifts `delidev.log` to `delidev.log.1` (and so on) when it reached
/// `max_bytes`. The oldest rotated file is dropped.
fn rotate_logs(dir: &Path, max_bytes: u64, keep: u32) -> io::Result<()> {
    let active = log_file_path(dir, 0);
    match fs::metadata(&active) {
        Ok(meta) if meta.len() >= max_bytes => {}
        Ok(_) => return Ok(()),
        Err(err) if err.kind() == io::ErrorKind::NotFound => return Ok(()),
        Err(err) => return Err(err),
    }
    // `rename` replaces an existing destination on every platform Rust
    // supports (Windows uses `MOVEFILE_REPLACE_EXISTING`), so the oldest file
    // is overwritten by the shift below.
    for index in (1..=keep).rev() {
        let from = log_file_path(dir, index - 1);
        match fs::rename(&from, log_file_path(dir, index)) {
            Ok(()) => {}
            Err(err) if err.kind() == io::ErrorKind::NotFound => {}
            Err(err) => return Err(err),
        }
    }
    Ok(())
}

/// Creates the log directory, rotates old files and opens the active file for
/// appending.
fn open_log_file(dir: &Path, max_bytes: u64, keep: u32) -> io::Result<File> {
    fs::create_dir_all(dir)?;
    rotate_logs(dir, max_bytes, keep)?;
    OpenOptions::new()
        .create(true)
        .append(true)
        .open(log_file_path(dir, 0))
}

/// Writer handle that locks the shared log file for each event.
#[derive(Clone)]
struct SharedFile(Arc<Mutex<File>>);

impl Write for SharedFile {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        // A poisoned lock only means another thread panicked while logging;
        // the file itself is still usable.
        self.0
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .write(buf)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.0
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .flush()
    }
}

impl<'a> MakeWriter<'a> for SharedFile {
    type Writer = SharedFile;

    fn make_writer(&'a self) -> Self::Writer {
        self.clone()
    }
}

/// Installs the structured logger.
///
/// Events go to stderr. ANSI color is on by default there. A non-empty
/// `NO_COLOR` turns it off (<https://no-color.org>).
///
/// On Windows, events also go to `delidev.log` in
/// `%LOCALAPPDATA%\io.delino.delidev\logs` (the Tauri application log
/// directory), without ANSI escapes, because a release build starts from File
/// Explorer without a standard error handle and Rust silently discards stderr
/// writes then. The file follows the same `DELIDEV_LOG` filter. When the file
/// sink cannot be set up, the app continues with stderr only and reports the
/// failure on stderr when stderr exists.
///
/// On iOS debug builds, the `tauri::mobile_entry_point` expansion redirects
/// stdout and stderr into pipes before the app entry point runs, and the Tauri
/// Swift logger forwards each captured chunk to Apple unified logging with an
/// `[stderr]` prefix, so this logger's output reaches unified logging. That
/// logger is off by default in iOS release builds, so the process stderr is not
/// visible there. Android does not show the process stderr, and a platform log
/// sink is not part of the scaffold. The native log visibility is not verified
/// on a device or simulator; it follows from the pinned Tauri sources.
pub fn init() {
    let filter = log_filter(std::env::var(LOG_FILTER_ENV).ok().as_deref());
    let ansi = std::env::var_os("NO_COLOR").is_none_or(|value| value.is_empty());

    let file_sink = if cfg!(windows) {
        match log_dir(std::env::var_os("LOCALAPPDATA")) {
            Some(dir) => match open_log_file(&dir, MAX_LOG_FILE_BYTES, ROTATED_LOG_FILES) {
                Ok(file) => Some(SharedFile(Arc::new(Mutex::new(file)))),
                Err(err) => {
                    eprintln!(
                        "delidev: cannot open the log file in {}: {err}",
                        dir.display()
                    );
                    None
                }
            },
            None => {
                eprintln!("delidev: cannot open the log file: LOCALAPPDATA is not set");
                None
            }
        }
    } else {
        None
    };

    // `try_init` fails only when a global subscriber already exists, which is
    // harmless: the earlier subscriber keeps receiving the events.
    let _ = tracing_subscriber::registry()
        .with(filter)
        .with(
            tracing_subscriber::fmt::layer()
                .with_ansi(ansi)
                .with_writer(io::stderr),
        )
        .with(file_sink.map(|sink| {
            tracing_subscriber::fmt::layer()
                .with_ansi(false)
                .with_writer(sink)
        }))
        .try_init();
}

#[cfg(test)]
mod tests {
    use super::*;

    fn level_hint(value: Option<&str>) -> Option<LevelFilter> {
        log_filter(value).max_level_hint()
    }

    #[test]
    fn unset_variable_selects_info() {
        assert_eq!(level_hint(None), Some(LevelFilter::INFO));
    }

    #[test]
    fn empty_value_selects_info() {
        assert_eq!(level_hint(Some("")), Some(LevelFilter::INFO));
    }

    #[test]
    fn separator_only_value_selects_info() {
        assert_eq!(level_hint(Some(",")), Some(LevelFilter::INFO));
    }

    #[test]
    fn whitespace_only_value_selects_info() {
        assert_eq!(level_hint(Some(" ")), Some(LevelFilter::INFO));
    }

    #[test]
    fn explicit_level_is_kept() {
        assert_eq!(level_hint(Some("debug")), Some(LevelFilter::DEBUG));
    }

    #[test]
    fn invalid_directive_selects_info() {
        assert_eq!(
            level_hint(Some("lolwut=notalevel")),
            Some(LevelFilter::INFO)
        );
    }

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "delidev-logging-{name}-{}-{:?}",
            std::process::id(),
            std::thread::current().id()
        ));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).expect("create the test directory");
        dir
    }

    #[test]
    fn log_dir_joins_identifier_and_logs() {
        let dir = log_dir(Some("C:\\Users\\a\\AppData\\Local".into())).expect("directory");
        assert!(dir.ends_with(Path::new(APP_IDENTIFIER).join("logs")));
    }

    #[test]
    fn log_dir_requires_a_value() {
        assert_eq!(log_dir(None), None);
        assert_eq!(log_dir(Some("".into())), None);
    }

    #[test]
    fn small_file_is_not_rotated() {
        let dir = temp_dir("small");
        fs::write(log_file_path(&dir, 0), "abc").unwrap();
        rotate_logs(&dir, 10, 2).unwrap();
        assert!(log_file_path(&dir, 0).exists());
        assert!(!log_file_path(&dir, 1).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn rotation_keeps_a_bounded_history() {
        let dir = temp_dir("rotate");
        for generation in 0..5 {
            fs::write(log_file_path(&dir, 0), format!("gen{generation}0123456789")).unwrap();
            rotate_logs(&dir, 10, 2).unwrap();
            assert!(!log_file_path(&dir, 0).exists());
        }
        // Generations 4, 3 and 2 were the newest rotated; only two remain.
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 1)).unwrap(),
            "gen40123456789"
        );
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 2)).unwrap(),
            "gen30123456789"
        );
        assert!(!log_file_path(&dir, 3).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn open_log_file_creates_missing_directories_and_appends() {
        let dir = temp_dir("open").join("nested").join("logs");
        for line in ["first\n", "second\n"] {
            let mut file = open_log_file(&dir, MAX_LOG_FILE_BYTES, 2).unwrap();
            file.write_all(line.as_bytes()).unwrap();
        }
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 0)).unwrap(),
            "first\nsecond\n"
        );
        fs::remove_dir_all(dir.parent().unwrap().parent().unwrap()).unwrap();
    }

    #[test]
    fn directory_that_is_a_file_fails() {
        let base = temp_dir("blocked");
        let blocker = base.join("logs");
        fs::write(&blocker, "not a directory").unwrap();
        assert!(open_log_file(&blocker, MAX_LOG_FILE_BYTES, 2).is_err());
        fs::remove_dir_all(&base).unwrap();
    }

    #[test]
    fn file_sink_output_has_no_ansi_and_honors_the_filter() {
        let dir = temp_dir("sink");
        let file = open_log_file(&dir, MAX_LOG_FILE_BYTES, 2).unwrap();
        let subscriber = tracing_subscriber::registry()
            .with(log_filter(Some("warn")))
            .with(
                tracing_subscriber::fmt::layer()
                    .with_ansi(false)
                    .with_writer(SharedFile(Arc::new(Mutex::new(file)))),
            );
        tracing::subscriber::with_default(subscriber, || {
            tracing::info!(version = "1", "filtered out");
            tracing::warn!(version = "1", "kept event");
        });
        let content = fs::read_to_string(log_file_path(&dir, 0)).unwrap();
        assert!(content.contains("kept event"));
        assert!(content.contains("version=\"1\""));
        assert!(!content.contains("filtered out"));
        assert!(!content.contains('\u{1b}'), "unexpected ANSI: {content:?}");
        fs::remove_dir_all(&dir).unwrap();
    }
}
