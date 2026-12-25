// SPDX-License-Identifier: Apache-2.0

use std::{
    fs::{self, File, OpenOptions, TryLockError},
    io::{self, Write},
    path::{Path, PathBuf},
    sync::{Arc, Mutex, MutexGuard, PoisonError},
};

use tracing_subscriber::{
    EnvFilter,
    filter::{LevelFilter, filter_fn},
    fmt::MakeWriter,
    layer::SubscriberExt,
    util::SubscriberInitExt,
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
/// Name of the lock file that marks the active sinks. Every running sink holds
/// a shared lock on it for its whole lifetime, and a start rotates only when
/// it can take the exclusive lock, which proves that no sink is active. Like
/// the rotation lock file, it is not a rotation generation, and rotation never
/// moves or deletes it.
const SINK_LOCK_FILE_NAME: &str = "delidev.log.sink";
/// Size at which the active log file rotates at the next start.
const MAX_LOG_FILE_BYTES: u64 = 1024 * 1024;
/// Number of rotated files kept next to the active file
/// (`delidev.log.1` is the newest). Retained history is therefore bounded to
/// `(ROTATED_LOG_FILES + 1)` files. The size is checked only when a file is
/// opened and writes are never size-checked, so a file can exceed
/// `MAX_LOG_FILE_BYTES` and the files have no total size bound.
const ROTATED_LOG_FILES: u32 = 2;

/// Crates whose events can contain request URLs, headers or host names, or the
/// text of a notification.
const PRIVATE_TARGETS: [&str; 10] = [
    "h2",
    "hyper",
    "hyper_util",
    "notify_rust",
    "reqwest",
    "rustls",
    "rustls_platform_verifier",
    "tauri_plugin_notification",
    "tower",
    "zbus",
];

/// Drops the events of these crates. The privacy rules of the service
/// connections apply with every value of `DELIDEV_LOG`, so this check is
/// separate from the filter that the user controls.
fn is_loggable(target: &str) -> bool {
    let crate_name = target.split("::").next().unwrap_or(target);
    !PRIVATE_TARGETS.contains(&crate_name)
}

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

/// Opens the sink lock file, which marks the sinks that are active in the log
/// directory (see [`SINK_LOCK_FILE_NAME`]).
fn open_sink_lock(dir: &Path) -> io::Result<File> {
    OpenOptions::new()
        .create(true)
        .truncate(false)
        .write(true)
        .open(dir.join(SINK_LOCK_FILE_NAME))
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

/// The open active log file together with the shared sink lock that tells
/// later starts that this sink is active.
///
/// The file is declared first, so the sink lock stays held until the file is
/// closed. The operating system also releases the sink lock when the process
/// exits, so a crashed process never keeps later starts from rotating.
struct LogSink {
    file: File,
    // Held only for its lifetime; the lock is released when the handle drops.
    _sink_lock: File,
}

impl Write for LogSink {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        self.file.write(buf)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.file.flush()
    }
}

/// Creates the log directory, rotates old files and opens the active file for
/// appending.
///
/// Concurrent starts coordinate through an exclusive lock on
/// `delidev.log.lock` in the log directory. The size check, the rotation and
/// the creation of the active file run under that lock, so a second start
/// sees the fresh active file of the first one and does not rotate again.
///
/// A start rotates only when no other sink is active. Each running sink holds
/// a shared lock on `delidev.log.sink`, and a start rotates only when it takes
/// the exclusive lock on that file without waiting. Renaming the active file
/// under a running sink would leave that process writing into
/// `delidev.log.1` (Rust opens files with `FILE_SHARE_DELETE` on Windows), so
/// a start that finds another sink appends to the existing file and leaves the
/// archives intact. The returned sink keeps its own shared lock until it is
/// dropped.
fn open_log_file(dir: &Path, max_bytes: u64, keep: u32) -> io::Result<LogSink> {
    open_log_file_with(dir, max_bytes, keep, || {})
}

/// [`open_log_file`] with the callback of [`rotate_logs_with`].
fn open_log_file_with(
    dir: &Path,
    max_bytes: u64,
    keep: u32,
    after_size_check: impl FnOnce(),
) -> io::Result<LogSink> {
    fs::create_dir_all(dir)?;
    // The lock is released when `_lock` is dropped after the active file is
    // open, including on the error paths.
    let _lock = lock_rotation(dir)?;
    let sink_lock = open_sink_lock(dir)?;
    match sink_lock.try_lock() {
        Ok(()) => {
            // No sink holds a shared lock, so no other process writes to the
            // active file and the rotation cannot redirect a running sink.
            // Other starts cannot probe the sink lock before this one
            // releases the rotation lock, so replacing the exclusive lock
            // with a shared one leaves no window for a competing probe.
            rotate_logs_with(dir, max_bytes, keep, after_size_check)?;
            sink_lock.unlock()?;
        }
        Err(TryLockError::WouldBlock) => {
            // Another sink is active: append to its file and keep the
            // archives. The next start after every sink closed rotates.
        }
        Err(TryLockError::Error(err)) => return Err(err),
    }
    sink_lock.lock_shared()?;
    let file = OpenOptions::new()
        .create(true)
        .append(true)
        .open(log_file_path(dir, 0))?;
    Ok(LogSink {
        file,
        _sink_lock: sink_lock,
    })
}

/// Writer handle that locks the shared log file for each event.
///
/// The app uses it with a [`LogSink`]. Tests use other writers.
struct SharedFile<W = LogSink>(Arc<Mutex<W>>);

// A derived `Clone` would require `W: Clone`; a clone only shares the writer.
impl<W> Clone for SharedFile<W> {
    fn clone(&self) -> Self {
        Self(Arc::clone(&self.0))
    }
}

impl<W> SharedFile<W> {
    fn lock(&self) -> MutexGuard<'_, W> {
        // A poisoned lock only means another thread panicked while logging;
        // the file itself is still usable.
        self.0.lock().unwrap_or_else(PoisonError::into_inner)
    }
}

impl<W: Write> Write for SharedFile<W> {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        self.lock().write(buf)
    }

    /// Holds one lock until the whole buffer is written.
    ///
    /// `tracing-subscriber` writes each formatted event with one `write_all`
    /// call, and a file write can accept only a prefix of the buffer. The
    /// default `write_all` calls [`Self::write`] again for the rest, which
    /// releases the lock in between, so another thread could append its event
    /// inside this one.
    fn write_all(&mut self, buf: &[u8]) -> io::Result<()> {
        self.lock().write_all(buf)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.lock().flush()
    }
}

impl<'a, W: Write + 'a> MakeWriter<'a> for SharedFile<W> {
    type Writer = SharedFile<W>;

    fn make_writer(&'a self) -> Self::Writer {
        self.clone()
    }
}

/// Opens the Windows file sink. On failure, returns `None` and reports the
/// cause to `diagnostics`.
///
/// The report is best effort and ignores write errors. `eprintln!` panics when
/// stderr cannot be written (for example, a broken inherited pipe), and this
/// runs before Tauri starts, so a panic here would stop the app.
// Only the Windows branch of `init` needs this; tests cover it on every
// platform.
fn open_file_sink(
    local_app_data: Option<std::ffi::OsString>,
    diagnostics: &mut impl Write,
) -> Option<SharedFile> {
    let Some(dir) = log_dir(local_app_data) else {
        let _ = writeln!(
            diagnostics,
            "delidev: cannot open the log file: LOCALAPPDATA is not set"
        );
        return None;
    };
    match open_log_file(&dir, MAX_LOG_FILE_BYTES, ROTATED_LOG_FILES) {
        Ok(file) => Some(SharedFile(Arc::new(Mutex::new(file)))),
        Err(err) => {
            let _ = writeln!(
                diagnostics,
                "delidev: cannot open the log file in {}: {err}",
                dir.display()
            );
            None
        }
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
/// failure on stderr when stderr can be written.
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
        open_file_sink(std::env::var_os("LOCALAPPDATA"), &mut io::stderr())
    } else {
        None
    };

    // `try_init` fails only when a global subscriber already exists, which is
    // harmless: the earlier subscriber keeps receiving the events.
    let _ = tracing_subscriber::registry()
        .with(filter)
        .with(filter_fn(|metadata| is_loggable(metadata.target())))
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
    fn network_crates_never_log() {
        assert!(is_loggable("delidev_lib::operation"));
        assert!(is_loggable("tauri::app"));
        assert!(!is_loggable("hyper_util::client::legacy::connect::http"));
        assert!(!is_loggable("reqwest::connect"));
        assert!(!is_loggable("h2"));
        assert!(!is_loggable("zbus::connection"));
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

    /// Serializes the child spawn of
    /// [`start_with_a_sink_in_another_process_keeps_archives`] with the tests
    /// that assert on the release of a sink lock. On Unix, `fork` copies every
    /// open file descriptor of the test process into the child until the child
    /// calls `exec`, and a `flock` lock lasts until every copy of its open file
    /// description is closed. A sink dropped by another test thread during
    /// that window would therefore still look active. Windows handles are not
    /// inherited, and nothing outside tests forks while it holds a sink.
    static SPAWN_GUARD: std::sync::Mutex<()> = std::sync::Mutex::new(());

    /// Seeds an oversized active file and two archives.
    fn seed_oversized_log(dir: &Path) {
        fs::write(log_file_path(dir, 0), "OLD-ACTIVE-0123456789").unwrap();
        fs::write(log_file_path(dir, 1), "OLD-1").unwrap();
        fs::write(log_file_path(dir, 2), "OLD-2").unwrap();
    }

    /// Asserts that rotation moved the seeded files by exactly one generation.
    fn assert_rotated_once(dir: &Path) {
        assert_eq!(
            fs::read_to_string(log_file_path(dir, 1)).unwrap(),
            "OLD-ACTIVE-0123456789"
        );
        assert_eq!(fs::read_to_string(log_file_path(dir, 2)).unwrap(), "OLD-1");
        assert!(!log_file_path(dir, 3).exists());
    }

    /// Asserts that no start rotated: the seeded archives are unchanged.
    fn assert_archives_intact(dir: &Path) {
        assert_eq!(fs::read_to_string(log_file_path(dir, 1)).unwrap(), "OLD-1");
        assert_eq!(fs::read_to_string(log_file_path(dir, 2)).unwrap(), "OLD-2");
        assert!(!log_file_path(dir, 3).exists());
    }

    /// A start that finds an active sink must not rename the active file under
    /// it: it appends and keeps the archives. Once every sink is closed, the
    /// next start rotates the oversized file once.
    #[test]
    fn start_with_an_active_sink_appends_and_keeps_archives() {
        let _spawn_guard = SPAWN_GUARD.lock().unwrap_or_else(PoisonError::into_inner);
        let dir = temp_dir("sink-active");
        // The first sink is the only start that rotates the seeded files.
        let mut first = open_log_file(&dir, 16, 2).unwrap();
        first
            .write_all(b"first sink line, past the limit\n")
            .unwrap();
        seed_archives(&dir);

        // The active file is oversized now, but the first sink still writes
        // to it, so the second start appends instead of rotating.
        let mut second = open_log_file(&dir, 16, 2).unwrap();
        second.write_all(b"second sink line\n").unwrap();
        first.write_all(b"first sink again\n").unwrap();
        assert_archives_intact(&dir);
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 0)).unwrap(),
            "first sink line, past the limit\nsecond sink line\nfirst sink again\n"
        );

        // One closed sink is not enough: the other one still writes.
        drop(first);
        drop(open_log_file(&dir, 16, 2).unwrap());
        assert_archives_intact(&dir);

        // After every sink closed, the next start rotates once.
        drop(second);
        drop(open_log_file(&dir, 16, 2).unwrap());
        assert_eq!(
            fs::read_to_string(log_file_path(&dir, 1)).unwrap(),
            "first sink line, past the limit\nsecond sink line\nfirst sink again\n"
        );
        assert_eq!(fs::read_to_string(log_file_path(&dir, 2)).unwrap(), "OLD-1");
        assert!(!log_file_path(&dir, 3).exists());
        assert_eq!(fs::read_to_string(log_file_path(&dir, 0)).unwrap(), "");
        fs::remove_dir_all(&dir).unwrap();
    }

    /// Replaces the archives with a known pair next to the current active
    /// file.
    fn seed_archives(dir: &Path) {
        fs::write(log_file_path(dir, 1), "OLD-1").unwrap();
        fs::write(log_file_path(dir, 2), "OLD-2").unwrap();
    }

    #[test]
    fn rotation_without_an_active_sink_shifts_once() {
        let dir = temp_dir("sink-idle");
        seed_oversized_log(&dir);
        drop(open_log_file(&dir, 16, 2).unwrap());
        assert_rotated_once(&dir);
        // The sink lock file is not a rotation generation.
        assert!(dir.join(SINK_LOCK_FILE_NAME).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    /// Closing a sink must not leave it marked as active.
    #[test]
    fn dropped_sink_releases_its_lock() {
        let _spawn_guard = SPAWN_GUARD.lock().unwrap_or_else(PoisonError::into_inner);
        let dir = temp_dir("sink-release");
        drop(open_log_file(&dir, 16, 2).unwrap());
        let probe = open_sink_lock(&dir).unwrap();
        assert!(
            probe.try_lock().is_ok(),
            "the dropped sink still holds a lock"
        );
        fs::remove_dir_all(&dir).unwrap();
    }

    /// Environment variable that selects the log directory of the sink holder
    /// child (see [`sink_holder_child`]).
    const SINK_HOLDER_DIR_ENV: &str = "DELIDEV_TEST_SINK_HOLDER_DIR";

    /// Child side of [`start_with_a_sink_in_another_process_keeps_archives`].
    /// Without the environment variable it does nothing. With it, the test
    /// binary acts as a second DeliDev process: it opens a sink, reports
    /// readiness and holds the sink until its standard input closes.
    #[test]
    fn sink_holder_child() {
        let Some(dir) = std::env::var_os(SINK_HOLDER_DIR_ENV) else {
            return;
        };
        let mut sink = open_log_file(Path::new(&dir), 16, 2).unwrap();
        sink.write_all(b"child line\n").unwrap();
        println!("sink-ready");
        io::stdout().flush().unwrap();
        let mut rest = Vec::new();
        io::Read::read_to_end(&mut io::stdin(), &mut rest).unwrap();
    }

    /// The issue scenario with a real second process: a relaunch while the
    /// first process still logs keeps the archives, and the first start after
    /// that process exits rotates once.
    #[test]
    fn start_with_a_sink_in_another_process_keeps_archives() {
        use std::{
            io::{BufRead, BufReader},
            process::{Command, Stdio},
        };

        let dir = temp_dir("sink-process");
        let spawn_guard = SPAWN_GUARD.lock().unwrap_or_else(PoisonError::into_inner);
        let mut child = Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "logging::tests::sink_holder_child",
                "--nocapture",
            ])
            .env(SINK_HOLDER_DIR_ENV, &dir)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::inherit())
            .spawn()
            .unwrap();
        drop(spawn_guard);
        let mut lines = BufReader::new(child.stdout.take().unwrap()).lines();
        loop {
            let line = lines
                .next()
                .expect("the child exited before it opened its sink")
                .unwrap();
            if line.trim() == "sink-ready" {
                break;
            }
        }
        seed_archives(&dir);
        // Make the active file oversized while the child's sink is open.
        let mut file = OpenOptions::new()
            .append(true)
            .open(log_file_path(&dir, 0))
            .unwrap();
        file.write_all(b"0123456789abcdef0123456789\n").unwrap();
        drop(file);

        let mut relaunch = open_log_file(&dir, 16, 2).unwrap();
        relaunch.write_all(b"relaunch line\n").unwrap();
        assert_archives_intact(&dir);
        assert!(
            fs::read_to_string(log_file_path(&dir, 0))
                .unwrap()
                .ends_with("relaunch line\n")
        );
        drop(relaunch);

        // The child exits, which releases its sink lock.
        drop(child.stdin.take());
        assert!(child.wait().unwrap().success());
        drop(open_log_file(&dir, 16, 2).unwrap());
        let rotated = fs::read_to_string(log_file_path(&dir, 1)).unwrap();
        assert!(rotated.ends_with("relaunch line\n"), "{rotated:?}");
        assert_eq!(fs::read_to_string(log_file_path(&dir, 2)).unwrap(), "OLD-1");
        assert!(!log_file_path(&dir, 3).exists());
        fs::remove_dir_all(&dir).unwrap();
    }

    /// A stderr that cannot be written, like a broken inherited pipe.
    struct BrokenWriter;

    impl Write for BrokenWriter {
        fn write(&mut self, _: &[u8]) -> io::Result<usize> {
            Err(io::ErrorKind::BrokenPipe.into())
        }

        fn flush(&mut self) -> io::Result<()> {
            Err(io::ErrorKind::BrokenPipe.into())
        }
    }

    #[test]
    fn missing_local_app_data_reports_the_cause() {
        let mut diagnostics = Vec::new();
        assert!(open_file_sink(None, &mut diagnostics).is_none());
        assert_eq!(
            String::from_utf8(diagnostics).unwrap(),
            "delidev: cannot open the log file: LOCALAPPDATA is not set\n"
        );
        assert!(open_file_sink(None, &mut BrokenWriter).is_none());
    }

    #[test]
    fn file_open_failure_reports_the_cause() {
        // `LOCALAPPDATA` that is a file makes the directory creation fail.
        let base = temp_dir("report-open");
        let blocker = base.join("local-app-data");
        fs::write(&blocker, "not a directory").unwrap();
        let mut diagnostics = Vec::new();
        assert!(open_file_sink(Some(blocker.clone().into()), &mut diagnostics).is_none());
        let message = String::from_utf8(diagnostics).unwrap();
        let dir = log_dir(Some(blocker.clone().into())).unwrap();
        assert!(
            message.starts_with(&format!(
                "delidev: cannot open the log file in {}: ",
                dir.display()
            )),
            "{message:?}"
        );
        assert!(open_file_sink(Some(blocker.into()), &mut BrokenWriter).is_none());
        fs::remove_dir_all(&base).unwrap();
    }

    #[test]
    fn directory_that_is_a_file_fails() {
        let base = temp_dir("blocked");
        let blocker = base.join("logs");
        fs::write(&blocker, "not a directory").unwrap();
        assert!(open_log_file(&blocker, MAX_LOG_FILE_BYTES, 2).is_err());
        fs::remove_dir_all(&base).unwrap();
    }

    /// Keeps the written bytes and accepts at most `max_write` bytes in one
    /// `write` call, like a file write that returns a positive short count.
    struct ShortWriter {
        written: Vec<u8>,
        max_write: usize,
    }

    impl Write for ShortWriter {
        fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
            let count = buf.len().min(self.max_write);
            self.written.extend_from_slice(&buf[..count]);
            Ok(count)
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    /// Emits events from several threads through the file layer and asserts
    /// that every event is one complete line. The threads run at the same
    /// time, so a lock that is released inside an event lets another event in.
    fn assert_concurrent_events_stay_intact(max_write: usize) {
        const THREADS: usize = 4;
        const EVENTS: usize = 500;
        const PAYLOAD: &str = "0123456789012345678901234567890123456789";

        let sink = SharedFile(Arc::new(Mutex::new(ShortWriter {
            written: Vec::new(),
            max_write,
        })));
        // Only the message, so each expected line is known exactly.
        let dispatch = tracing::Dispatch::new(
            tracing_subscriber::registry().with(
                tracing_subscriber::fmt::layer()
                    .with_ansi(false)
                    .without_time()
                    .with_level(false)
                    .with_target(false)
                    .with_writer(sink.clone()),
            ),
        );
        let start = Arc::new(std::sync::Barrier::new(THREADS));
        let workers: Vec<_> = (0..THREADS)
            .map(|thread| {
                let dispatch = dispatch.clone();
                let start = Arc::clone(&start);
                std::thread::spawn(move || {
                    tracing::dispatcher::with_default(&dispatch, || {
                        start.wait();
                        for event in 0..EVENTS {
                            tracing::info!("thread {thread} event {event} {PAYLOAD} end");
                        }
                    });
                })
            })
            .collect();
        for worker in workers {
            worker.join().unwrap();
        }

        let content = String::from_utf8(sink.lock().written.clone()).unwrap();
        let mut lines: Vec<&str> = content.lines().map(str::trim).collect();
        lines.sort_unstable();
        let mut expected: Vec<String> = (0..THREADS)
            .flat_map(|thread| {
                (0..EVENTS).map(move |event| format!("thread {thread} event {event} {PAYLOAD} end"))
            })
            .collect();
        expected.sort_unstable();
        let broken = lines.iter().find(|line| {
            expected
                .binary_search_by(|item| item.as_str().cmp(line))
                .is_err()
        });
        assert_eq!(broken, None, "an event is not an intact line");
        assert_eq!(lines, expected);
    }

    #[test]
    fn short_writes_do_not_interleave_concurrent_events() {
        assert_concurrent_events_stay_intact(7);
    }

    #[test]
    fn full_writes_keep_concurrent_events_intact() {
        assert_concurrent_events_stay_intact(usize::MAX);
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
