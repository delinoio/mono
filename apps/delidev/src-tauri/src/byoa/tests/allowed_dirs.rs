// SPDX-License-Identifier: Apache-2.0

use super::*;

#[test]
fn allowed_dirs_validates_persists_and_removes() {
    let prefix = Prefix::new("dirs");
    let data_dir = prefix.0.join("data");
    let project = prefix.0.join("project");
    let second = prefix.0.join("second");
    fs::create_dir_all(&project).unwrap();
    fs::create_dir_all(&second).unwrap();
    let file = prefix.0.join("not-a-dir.txt");
    fs::write(&file, "x").unwrap();

    let store = AllowedDirs::new(data_dir.clone());
    assert!(store.list().unwrap().is_empty());

    // Reject relative, missing, and non-directory paths.
    assert_eq!(
        store.add("relative/path").unwrap_err().code,
        ErrorCode::InvalidArgument
    );
    assert_eq!(
        store
            .add(&prefix.0.join("missing").to_string_lossy())
            .unwrap_err()
            .code,
        ErrorCode::InvalidArgument
    );
    assert_eq!(
        store.add(&file.to_string_lossy()).unwrap_err().code,
        ErrorCode::InvalidArgument
    );

    let canonical = fs::canonicalize(&project)
        .unwrap()
        .to_string_lossy()
        .into_owned();
    let after_add = store.add(&project.to_string_lossy()).unwrap();
    assert_eq!(after_add, vec![canonical.clone()]);
    assert_eq!(read_stored(&data_dir).unwrap(), after_add);

    let canonical_second = fs::canonicalize(&second)
        .unwrap()
        .to_string_lossy()
        .into_owned();
    let both = vec![canonical.clone(), canonical_second.clone()];
    assert_eq!(store.add(second.to_str().unwrap()).unwrap(), both);

    // Adding the same directory again is idempotent.
    assert_eq!(store.add(&project.to_string_lossy()).unwrap(), both);

    // A new store instance reads the persisted directory list.
    let reloaded = AllowedDirs::new(data_dir);
    assert_eq!(reloaded.list().unwrap(), both);

    let remaining = vec![canonical_second];
    assert_eq!(reloaded.remove(&canonical).unwrap(), remaining);
    assert_eq!(reloaded.list().unwrap(), remaining);
}

#[test]
fn allowed_dirs_limit_preserves_the_saved_list() {
    let prefix = Prefix::new("dirs-limit");
    let data_dir = prefix.0.join("data");
    let store = AllowedDirs::new(data_dir.clone());
    for index in 0..MAX_ALLOWED_DIRS {
        let project = prefix.0.join(format!("project-{index}"));
        fs::create_dir(&project).unwrap();
        store.add(project.to_str().unwrap()).unwrap();
    }

    let target = data_dir.join(DIRS_FILE);
    let original = fs::read(&target).unwrap();
    let extra = prefix.0.join("extra");
    fs::create_dir(&extra).unwrap();
    assert_eq!(
        store.add(extra.to_str().unwrap()).unwrap_err().code,
        ErrorCode::InvalidArgument
    );
    assert_eq!(fs::read(&target).unwrap(), original);
}

#[cfg(unix)]
#[test]
fn unreadable_store_keeps_previous_approvals() {
    use std::os::unix::fs::PermissionsExt;

    let prefix = Prefix::new("unreadable-dirs");
    let data_dir = prefix.0.join("data");
    let first = prefix.0.join("first");
    let second = prefix.0.join("second");
    fs::create_dir_all(&first).unwrap();
    fs::create_dir_all(&second).unwrap();
    let store = AllowedDirs::new(data_dir.clone());
    let approved = store.add(first.to_str().unwrap()).unwrap();
    let target = data_dir.join(DIRS_FILE);
    let original = fs::read(&target).unwrap();
    let permissions = fs::metadata(&target).unwrap().permissions();

    fs::set_permissions(&target, fs::Permissions::from_mode(0o000)).unwrap();
    assert_eq!(
        fs::read(&target).unwrap_err().kind(),
        io::ErrorKind::PermissionDenied
    );
    let listed = store.list();
    let removed = store.remove(&approved[0]);
    let canceled = add_picked_directory(&store, None);
    let added = store.add(second.to_str().unwrap());
    fs::set_permissions(&target, permissions).unwrap();

    assert_eq!(fs::read(&target).unwrap(), original);
    assert_eq!(listed.unwrap_err().code, ErrorCode::StorageFailed);
    assert_eq!(removed.unwrap_err().code, ErrorCode::StorageFailed);
    assert_eq!(canceled.unwrap_err().code, ErrorCode::StorageFailed);
    assert_eq!(added.unwrap_err().code, ErrorCode::StorageFailed);
    assert_eq!(store.list().unwrap(), approved);
}

#[test]
fn write_stored_replaces_atomically_and_cleans_up_temp_files() {
    let prefix = Prefix::new("atomic");
    let data_dir = prefix.0.join("data");
    let first = vec!["/first".to_owned()];
    let second = vec!["/first".to_owned(), "/second".to_owned()];

    write_stored(&data_dir, &first).unwrap();
    assert_eq!(read_stored(&data_dir).unwrap(), first);

    write_stored(&data_dir, &second).unwrap();
    assert_eq!(read_stored(&data_dir).unwrap(), second);

    let leftover_temps = |dir: &Path| {
        fs::read_dir(dir)
            .unwrap()
            .filter_map(|entry| entry.ok())
            .filter(|entry| entry.file_name().to_string_lossy().ends_with(".tmp"))
            .count()
    };
    assert_eq!(leftover_temps(&data_dir), 0);

    // Replacing the target with a directory forces `fs::rename` to fail;
    // the temporary file must be removed and `StorageFailed` returned.
    let target = data_dir.join(DIRS_FILE);
    fs::remove_file(&target).unwrap();
    fs::create_dir(&target).unwrap();
    assert_eq!(
        write_stored(&data_dir, &first).unwrap_err().code,
        ErrorCode::StorageFailed
    );
    assert_eq!(leftover_temps(&data_dir), 0);
}

#[test]
fn add_picked_directory_handles_cancel_and_selection() {
    let prefix = Prefix::new("picked");
    let data_dir = prefix.0.join("data");
    let project = prefix.0.join("project");
    fs::create_dir_all(&project).unwrap();
    let file = prefix.0.join("file.txt");
    fs::write(&file, "x").unwrap();

    let store = AllowedDirs::new(data_dir);
    assert!(add_picked_directory(&store, None).unwrap().is_empty());

    let canonical = fs::canonicalize(&project)
        .unwrap()
        .to_string_lossy()
        .into_owned();
    assert_eq!(
        add_picked_directory(&store, Some(project)).unwrap(),
        vec![canonical.clone()]
    );

    // Canceling a subsequent picker leaves existing entries intact.
    assert_eq!(
        add_picked_directory(&store, None).unwrap(),
        vec![canonical.clone()]
    );

    // Rejecting a non-directory leaves existing entries intact.
    assert_eq!(
        add_picked_directory(&store, Some(file)).unwrap_err().code,
        ErrorCode::InvalidArgument
    );
    assert_eq!(store.list().unwrap(), vec![canonical]);
}
