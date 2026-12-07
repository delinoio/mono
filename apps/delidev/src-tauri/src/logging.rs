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
/// Name of the lock file that serializes rotation between processes. It is
/// not a rotation generation, and rotation never moves or deletes it.
const LOCK_FILE_NAME: &str = "delidev.log.lock";
/// Size at which the active log file rotates at the next start.
const MAX_LOG_FILE_BYTES: u64 = 1024 * 1024;
/// Number of rotated files kept next to the active file
/// (`delidev.log.1` is the newest). Retained history is therefore bounded to
/// `(ROTATED_LOG_FILES + 1)` files. The size is checked only when a file is
/// opened and writes are never size-checked, so a file can exceed
/// `MAX_LOG_FILE_BYTES` and the files have no total size bound.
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

/// Takes the exclusive cross-process lock that guards the size check, the
/// rotation and the opening of the active file, and blocks while another
/// process holds it.
///
/// The lock uses `File::lock` (`LockFileEx` on Windows, `flock` on Unix). The
/// operating system releases it when the returned handle is dropped or the
/// owning process exits, so a crashed starter never blocks later starts.
fn lock_rotation(dir: &Path) -> io::Result<File> {
    let lock = OpenOptions::new()
        .create(true)
        .truncate(false)
        .write(true)
        .open(dir.join(LOCK_FILE_NAME))?;
    lock.lock()?;
    Ok(lock)
}

/// Shifts `delidev.log` to `delidev.log.1` (and so on) when it reached
/// `max_bytes`. The oldest rotated file is dropped.
///
/// Callers that can run concurrently with another process must hold the
/// rotation lock (see [`lock_rotation`]); without it, two starts that both
/// saw an oversized file shift the generations twice and lose one.
// The production path calls `rotate_logs_with` through `open_log_file_with`;
// this wrapper serves the sequential rotation tests.
#[cfg(test)]
fn rotate_logs(dir: &Path, max_bytes: u64, keep: u32) -> io::Result<()> {
    rotate_logs_with(dir, max_bytes, keep, || {})
}

/// [`rotate_logs`] with a callback that runs right after the size check
/// decided to rotate and before the first rename. Tests use it to hold a
/// process at that exact point.
fn rotate_logs_with(
    dir: &Path,
    max_bytes: u64,
    keep: u32,
    after_size_check: impl FnOnce(),
) -> io::Result<()> {
    let active = log_file_path(dir, 0);
    match fs::metadata(&active) {
        Ok(meta) if meta.len() >= max_bytes => {}
        Ok(_) => return Ok(()),
        Err(err) if err.kind() == io::ErrorKind::NotFound => return Ok(()),
        Err(err) => return Err(err),
    }
    after_size_check();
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
///
/// Concurrent starts coordinate through an exclusive lock on
/// `delidev.log.lock` in the log directory. The size check, the rotation and
/// the creation of the active file run under that lock, so a second start
/// sees the fresh active file of the first one and does not rotate again.
fn open_log_file(dir: &Path, max_bytes: u64, keep: u32) -> io::Result<File> {
    open_log_file_with(dir, max_bytes, keep, || {})
}

/// [`open_log_file`] with the callback of [`rotate_logs_with`].
fn open_log_file_with(
    dir: &Path,
    max_bytes: u64,
    keep: u32,
    after_size_check: impl FnOnce(),
) -> io::Result<File> {
    fs::create_dir_all(dir)?;
    // The lock is released when `_lock` is dropped after the active file is
    // open, including on the error paths.
    let _lock = lock_rotation(dir)?;
    rotate_logs_with(dir, max_bytes, keep, after_size_check)?;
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

    /// How long a test waits to prove that an opener is blocked, and the
    /// longest a test waits for an event that must happen.
    const BLOCKED_PROBE: std::time::Duration = std::time::Duration::from_millis(300);
    const EVENT_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(20);

    #[test]
    fn open_log_file_waits_for_the_rotation_lock() {
        let dir = temp_dir("lock-blocks");
        let lock = lock_rotation(&dir).unwrap();
        let (sender, receiver) = std::sync::mpsc::channel();
        let opener = {
            let dir = dir.clone();
            std::thread::spawn(move || {
                let result = open_log_file(&dir, MAX_LOG_FILE_BYTES, 2).map(|_| ());
                sender.send(result).unwrap();
            })
        };
        assert!(
            receiver.recv_timeout(BLOCKED_PROBE).is_err(),
            "open_log_file finished while another holder had the rotation lock"
        );
        assert!(
            !log_file_path(&dir, 0).exists(),
            "the active file was created without the rotation lock"
        );
        drop(lock);
        receiver
            .recv_timeout(EVENT_TIMEOUT)
            .expect("open_log_file finishes after the lock is released")
            .unwrap();
        opener.join().unwrap();
        assert!(log_file_path(&dir, 0).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn rotation_lock_file_is_not_a_generation() {
        let dir = temp_dir("lock-file");
        fs::write(log_file_path(&dir, 0), "0123456789").unwrap();
        drop(open_log_file(&dir, 10, 2).unwrap());
        assert!(dir.join(LOCK_FILE_NAME).exists());
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 1)).unwrap(),
            "0123456789"
        );
        assert!(!log_file_path(&dir, 2).exists());
        // A second start finds the small fresh file and keeps every file.
        drop(open_log_file(&dir, 10, 2).unwrap());
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 1)).unwrap(),
            "0123456789"
        );
        assert!(dir.join(LOCK_FILE_NAME).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    /// Two starts see the same oversized active file. Each one waits, right
    /// after its size check, until the other one passed its own size check
    /// (or the rendezvous times out). Without the rotation lock both arrive
    /// and shift the generations twice, which drops the previous `.1`. With
    /// the lock the second start cannot arrive before the first one finished,
    /// the wait times out, and the second start rechecks the size under the
    /// lock and finds the fresh active file.
    #[test]
    fn concurrent_starts_keep_every_generation() {
        let dir = temp_dir("interleave");
        fs::write(log_file_path(&dir, 0), "OLD-ACTIVE-0123456789").unwrap();
        fs::write(log_file_path(&dir, 1), "OLD-1").unwrap();
        let arrived = Arc::new(std::sync::atomic::AtomicUsize::new(0));
        let openers: Vec<_> = (0..2)
            .map(|_| {
                let dir = dir.clone();
                let arrived = Arc::clone(&arrived);
                std::thread::spawn(move || {
                    open_log_file_with(&dir, 16, 2, || {
                        use std::sync::atomic::Ordering;
                        arrived.fetch_add(1, Ordering::SeqCst);
                        let deadline = std::time::Instant::now() + BLOCKED_PROBE;
                        while arrived.load(Ordering::SeqCst) < 2
                            && std::time::Instant::now() < deadline
                        {
                            std::thread::sleep(std::time::Duration::from_millis(5));
                        }
                    })
                    .unwrap()
                })
            })
            .collect();
        for opener in openers {
            drop(opener.join().unwrap());
        }
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 1)).unwrap(),
            "OLD-ACTIVE-0123456789"
        );
        assert_eq!(fs::read_to_string(log_file_path(&dir, 2)).unwrap(), "OLD-1");
        assert_eq!(fs::read_to_string(log_file_path(&dir, 0)).unwrap(), "");
        assert!(!log_file_path(&dir, 3).exists());
        fs::remove_dir_all(&dir).unwrap();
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
