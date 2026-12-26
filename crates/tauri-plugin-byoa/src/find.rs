// SPDX-License-Identifier: Apache-2.0

use std::{
    env,
    fs::Metadata,
    path::{Path, PathBuf},
};

#[cfg(windows)]
const PROGRAM: &str = "byoa.exe";
#[cfg(not(windows))]
const PROGRAM: &str = "byoa";

/// Finds `byoa`: the selected path, `PATH`, and then the known installation
/// directories. A desktop application on macOS does not get the `PATH` of the
/// user's shell, so `PATH` alone is not sufficient.
pub(crate) fn command(selected: Option<&Path>) -> Option<PathBuf> {
    if let Some(path) = selected {
        return is_program(path).then(|| path.to_path_buf());
    }
    let path = env::var_os("PATH").unwrap_or_default();
    find_in(env::split_paths(&path).chain(known_directories()))
}

fn find_in(directories: impl Iterator<Item = PathBuf>) -> Option<PathBuf> {
    directories
        // A relative entry would select a file of the current directory.
        .filter(|directory| directory.is_absolute())
        .map(|directory| directory.join(PROGRAM))
        .find(|path| is_program(path))
}

fn known_directories() -> impl Iterator<Item = PathBuf> {
    let mut directories = Vec::new();
    if let Some(home) = env::home_dir() {
        directories.push(home.join(".local/bin"));
        directories.push(home.join("go/bin"));
    }
    if cfg!(windows) {
        if let Some(local) = env::var_os("LOCALAPPDATA") {
            directories.push(Path::new(&local).join("Microsoft/WinGet/Links"));
        }
    } else {
        directories.push("/opt/homebrew/bin".into());
        directories.push("/usr/local/bin".into());
        directories.push("/home/linuxbrew/.linuxbrew/bin".into());
    }
    directories.into_iter()
}

fn is_program(path: &Path) -> bool {
    path.is_absolute()
        && path
            .metadata()
            .is_ok_and(|metadata| metadata.is_file() && is_executable(&metadata))
}

#[cfg(unix)]
fn is_executable(metadata: &Metadata) -> bool {
    use std::os::unix::fs::PermissionsExt;
    metadata.permissions().mode() & 0o111 != 0
}

/// Windows has no execute permission. The extension selects the program.
#[cfg(not(unix))]
fn is_executable(_metadata: &Metadata) -> bool {
    true
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_selected_path_has_no_fallback() {
        assert_eq!(command(Some(Path::new("/missing/byoa"))), None);
        assert_eq!(command(Some(Path::new("byoa"))), None);
        let this = env::current_exe().unwrap();
        assert_eq!(command(Some(&this)), Some(this));
    }

    #[test]
    fn relative_directories_are_ignored() {
        assert_eq!(find_in(["".into(), ".".into()].into_iter()), None);
    }
}
