// SPDX-License-Identifier: Apache-2.0
use std::{
    fs::{self, File, OpenOptions},
    io::{self, Write},
    path::Path,
};

/// Options for a file that only the current user can read.
fn private_file_options() -> OpenOptions {
    let mut options = OpenOptions::new();
    options.read(true).write(true).create(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    options
}

/// Waits until no other app process has the lock, and keeps it until the caller
/// drops the file.
pub fn lock_private_file(directory: &Path, name: &str) -> io::Result<File> {
    create_private_directory(directory)?;
    let file = private_file_options()
        .truncate(false)
        .open(directory.join(name))?;
    match file.lock() {
        // A platform without file locks runs one app process.
        Err(error) if error.kind() != io::ErrorKind::Unsupported => Err(error),
        _ => Ok(file),
    }
}

/// Creates or replaces a file that only the current user can read.
pub fn write_private_file(path: &Path, bytes: &[u8]) -> io::Result<File> {
    let mut file = private_file_options().truncate(true).open(path)?;
    file.write_all(bytes)?;
    Ok(file)
}

pub fn create_private_directory(directory: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o700);
    builder.create(directory)
}
