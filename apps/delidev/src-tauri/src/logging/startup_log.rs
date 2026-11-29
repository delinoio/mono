// SPDX-License-Identifier: Apache-2.0

use std::{
    fs::{self, OpenOptions},
    io::{self, Seek, SeekFrom, Write},
    path::{Path, PathBuf},
};

const MAX_LOG_BYTES: u64 = 256 * 1024;

#[cfg(all(windows, not(debug_assertions)))]
pub(super) fn log_path(bundle_identifier: &str) -> Option<PathBuf> {
    // Follow Tauri's default app_log_dir before an app handle is available.
    let local_app_data = PathBuf::from(std::env::var_os("LOCALAPPDATA")?);
    local_app_data.is_absolute().then(|| {
        local_app_data
            .join(bundle_identifier)
            .join("logs")
            .join("startup.log")
    })
}

#[cfg(all(windows, not(debug_assertions)))]
pub(super) fn stderr() -> Option<io::Stderr> {
    use std::ffi::c_void;

    const STD_ERROR_HANDLE: u32 = -12_i32 as u32;

    #[link(name = "kernel32")]
    unsafe extern "system" {
        fn GetStdHandle(n_std_handle: u32) -> *mut c_void;
    }

    // Rust silently discards stderr writes for a null Windows standard handle.
    // SAFETY: GetStdHandle takes a selector and we do not dereference its
    // result.
    let handle = unsafe { GetStdHandle(STD_ERROR_HANDLE) };
    (!handle.is_null() && handle.addr() != usize::MAX).then(io::stderr)
}

pub(super) struct FallbackWriter<W> {
    stderr: Option<W>,
    path: Option<PathBuf>,
}

impl<W: Write> FallbackWriter<W> {
    pub(super) fn new(stderr: Option<W>, path: Option<PathBuf>) -> Self {
        Self { stderr, path }
    }
}

impl<W: Write> Write for FallbackWriter<W> {
    fn write(&mut self, event: &[u8]) -> io::Result<usize> {
        // tracing-subscriber passes a complete formatted event to write_all.
        let written = self
            .stderr
            .as_mut()
            .is_some_and(|stderr| stderr.write_all(event).is_ok());
        if !written && let Some(path) = &self.path {
            let _ = write_event(path, event);
        }
        Ok(event.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        if let Some(stderr) = &mut self.stderr {
            let _ = stderr.flush();
        }
        Ok(())
    }
}

fn write_event(path: &Path, event: &[u8]) -> io::Result<()> {
    if event.len() as u64 > MAX_LOG_BYTES {
        return Ok(());
    }
    if let Some(directory) = path.parent() {
        fs::create_dir_all(directory)?;
    }
    let mut file = OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(false)
        .open(path)?;
    // Keep the size check and write under the same lock across app instances.
    // Skip logging if the file is busy so diagnostics cannot hold up startup.
    file.try_lock()?;
    let size = file.seek(SeekFrom::End(0))?;
    if size > MAX_LOG_BYTES - event.len() as u64 {
        file.set_len(0)?;
        file.rewind()?;
    }
    file.write_all(event)
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicUsize, Ordering};

    use super::*;

    struct TestDirectory(PathBuf);

    impl TestDirectory {
        fn new() -> Self {
            static NEXT_ID: AtomicUsize = AtomicUsize::new(0);
            let directory = std::env::temp_dir().join(format!(
                "delidev-startup-log-{}-{}",
                std::process::id(),
                NEXT_ID.fetch_add(1, Ordering::Relaxed)
            ));
            fs::create_dir(&directory).unwrap();
            Self(directory)
        }

        fn log_path(&self) -> PathBuf {
            self.0.join("logs").join("startup.log")
        }
    }

    impl Drop for TestDirectory {
        fn drop(&mut self) {
            let _ = fs::remove_dir_all(&self.0);
        }
    }

    #[test]
    fn writable_stderr_takes_priority() {
        let directory = TestDirectory::new();
        let path = directory.log_path();
        let mut stderr = Vec::new();
        let mut writer = FallbackWriter::new(Some(&mut stderr), Some(path.clone()));

        writer.write_all(b"starting delidev\n").unwrap();

        assert_eq!(stderr, b"starting delidev\n");
        assert!(!path.exists());
    }

    #[test]
    fn absent_stderr_uses_bounded_log() {
        let directory = TestDirectory::new();
        let path = directory.log_path();
        let mut writer = FallbackWriter::<io::Stderr>::new(None, Some(path.clone()));
        let event = b"starting delidev\n";
        let old_log = vec![b'x'; MAX_LOG_BYTES as usize - event.len()];

        writer.write_all(&old_log).unwrap();
        writer.write_all(event).unwrap();
        assert_eq!(fs::metadata(&path).unwrap().len(), MAX_LOG_BYTES);

        writer
            .write_all(&vec![b'x'; MAX_LOG_BYTES as usize + 1])
            .unwrap();
        assert_eq!(fs::metadata(&path).unwrap().len(), MAX_LOG_BYTES);

        writer.write_all(event).unwrap();
        assert_eq!(fs::read(path).unwrap(), event);
    }

    #[test]
    fn failed_stderr_uses_fallback() {
        let directory = TestDirectory::new();
        let path = directory.log_path();
        let failed_stderr = &mut [][..];
        let mut writer = FallbackWriter::new(Some(failed_stderr), Some(path.clone()));

        writer.write_all(b"starting delidev\n").unwrap();

        assert_eq!(fs::read(path).unwrap(), b"starting delidev\n");
    }

    #[test]
    fn unusable_fallback_does_not_propagate_error() {
        let directory = TestDirectory::new();
        let path = directory.log_path();
        fs::write(path.parent().unwrap(), b"blocks log directory creation").unwrap();
        let mut writer = FallbackWriter::<io::Stderr>::new(None, Some(path.clone()));

        writer.write_all(b"starting delidev\n").unwrap();

        assert!(!path.exists());
    }
}
