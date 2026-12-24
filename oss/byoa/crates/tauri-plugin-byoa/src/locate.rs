// SPDX-License-Identifier: Apache-2.0

//! Search for the `byoa` program. An application that the macOS desktop starts
//! does not have the `PATH` of the shell of the user, so the search continues
//! in the usual installation directories.

use std::{
    env,
    path::{Path, PathBuf},
};

const PROGRAM: &str = if cfg!(windows) { "byoa.exe" } else { "byoa" };

/// Returns the selected program, or the first one of `PATH` and the
/// installation directories. A selection that is not a program gives `None`.
pub(crate) fn find(selected: Option<&Path>) -> Option<PathBuf> {
    if let Some(path) = selected {
        return is_program(path).then(|| path.to_owned());
    }
    let path = env::var_os("PATH").unwrap_or_default();
    search(env::split_paths(&path).chain(directories(env::home_dir().as_deref())))
}

fn search(directories: impl Iterator<Item = PathBuf>) -> Option<PathBuf> {
    directories
        // A relative entry depends on the working directory, which can be a
        // directory of another person.
        .filter(|directory| directory.is_absolute())
        .map(|directory| directory.join(PROGRAM))
        .find(|path| is_program(path))
}

fn directories(home: Option<&Path>) -> Vec<PathBuf> {
    let mut directories: Vec<PathBuf> = home
        .map(|home| {
            [".local/bin", "go/bin", "bin"]
                .iter()
                .map(|name| home.join(name))
                .collect()
        })
        .unwrap_or_default();
    if cfg!(windows) {
        if let Some(home) = home {
            directories.push(home.join("scoop/shims"));
        }
        if let Some(data) = env::var_os("LOCALAPPDATA") {
            directories.push(Path::new(&data).join("Microsoft/WinGet/Links"));
        }
    } else {
        directories.extend(
            [
                "/opt/homebrew/bin",
                "/usr/local/bin",
                "/home/linuxbrew/.linuxbrew/bin",
                "/usr/bin",
            ]
            .map(PathBuf::from),
        );
    }
    directories
}

#[cfg(unix)]
fn is_program(path: &Path) -> bool {
    use std::os::unix::fs::PermissionsExt;

    path.metadata()
        .is_ok_and(|data| data.is_file() && data.permissions().mode() & 0o111 != 0)
}

#[cfg(not(unix))]
fn is_program(path: &Path) -> bool {
    path.is_file()
}

#[cfg(all(test, unix))]
mod tests {
    use std::fs;

    use super::*;
    use crate::connection::tests::program;

    #[test]
    fn the_first_program_wins() {
        let root = tempfile::tempdir().unwrap();
        let [none, plain, first, second] = ["none", "plain", "first", "second"].map(|name| {
            let dir = root.path().join(name);
            fs::create_dir(&dir).unwrap();
            dir
        });
        // A file that is not executable is not a program.
        fs::write(plain.join(PROGRAM), "").unwrap();
        for dir in [&first, &second] {
            program(dir, PROGRAM);
        }
        let list = [
            PathBuf::from("relative"),
            none,
            plain,
            first.clone(),
            second,
        ];
        assert_eq!(search(list.into_iter()), Some(first.join(PROGRAM)));
        assert_eq!(search([].into_iter()), None);
    }

    #[test]
    fn a_missing_selection_is_not_replaced() {
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(find(Some(&dir.path().join("byoa"))), None);
        assert_eq!(find(Some(dir.path())), None);
        let path = program(dir.path(), "selected");
        assert_eq!(find(Some(&path)), Some(path));
    }
}
