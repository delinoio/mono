# Snapshots and templates

A snapshot saves the disk of a sandbox. A template gives a snapshot a name. You can create many sandboxes from one snapshot or template, and each one gets its own copy of the disk.

Use them to install tools once and have them ready in every later sandbox.

## Prepare a template {#prepare}

This example needs a [Linux image with a package manager](/guide/ownsand/larger-linux-image).

1. Create a sandbox and install your tools:

   ```sh
   delino ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   delino ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Remove credentials and data that later users must not get. A snapshot contains all files on the disk.
3. Take the snapshot:

   ```sh
   delino ownsand snapshot create <sandbox-id>
   ```

   The output includes a `snapshot_id` and the state `SNAPSHOT_STATE_CREATING`.

4. Wait until the snapshot is ready. Run this command again until the state is `SNAPSHOT_STATE_READY`:

   ```sh
   delino ownsand snapshot get <snapshot-id>
   ```

5. Make the template:

   ```sh
   delino ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Create sandboxes from it. The disk must be at least as large as the snapshot disk.

   ```sh
   delino ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

You can then delete the first sandbox. The snapshot stays.

In the console, open the sandbox and select **Take snapshot**. Then open **Snapshots**. Each ready snapshot has the actions **Export**, **Make template** and **Delete**. The template appears in the **Templates** list, and you can choose it as a source in the **Create a sandbox** form.

## What a snapshot contains {#contents}

- A snapshot contains the full disk. When you create a sandbox from it, no programs are running yet, because the sandbox starts from the disk like a computer that you turn on.
- `/tmp`, `/run` and `/dev/shm` of a Linux sandbox are in memory, so their files are gone after a new start.
- A running sandbox pauses for a short time while the device copies the disk, then continues. On Linux devices in `OUTBOUND` mode, disk-only snapshots run a best-effort sync and freeze the guest root filesystem through `ownsand-guest`. This requires a Linux image with a compatible guest helper, or capture fails with `FAILED_PRECONDITION`. Files that a program has not written to the disk yet can still be missing. For application-level consistency in databases, stop the program first.
- You can take a snapshot of a running or paused sandbox.

### Memory state

For a sandbox with the network mode `none` on a Linux device or a Mac, the snapshot can also contain the memory. A new sandbox then continues with the running programs. All these conditions must apply:

- The new sandbox runs on the device that took the snapshot.
- It has the same vCPUs, memory and disk size as the snapshot, and the network mode `none`.
- The hypervisor of the device can read the saved memory.

If any condition is not met, OwnSand starts the sandbox normally from the disk. The sandbox's `restore_path` field shows what happened: `SANDBOX_RESTORE_PATH_MEMORY_STATE` or `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Warning:** The memory can contain passwords and keys from the programs that were running. Treat such a snapshot like a secret.

## Local and exported snapshots {#export}

A new snapshot stays on the device that took it. Only this device can create sandboxes from it. If you need it on other devices, export it. OwnSand then stores a copy in Delino's cloud storage.

1. In the console, open **Snapshots**, and select **Export**. In the CLI:

   ```sh
   delino ownsand snapshot export <snapshot-id>
   ```

2. Wait until the console shows **Exported**. In the CLI, `export_state` is `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Create a sandbox from the snapshot or its template. If the selected device has no copy, it downloads the snapshot first. The sandbox stays in the creating state during the download. The download must finish within 2 hours and, if the sandbox has a maximum TTL, before that TTL ends.

| Export state           | Meaning                                                                                                                    |
| ---------------------- | -------------------------------------------------------------------------------------------------------------------------- |
| **Only on its device** | The snapshot is local                                                                                                      |
| **Exporting**          | The device is uploading the snapshot                                                                                       |
| **Exported**           | The copy is complete                                                                                                       |
| **Export failed**      | The upload stopped, for example because the device was offline or the export stayed unfinished for 7 days. Export it again |

Before you export, consider these points:

- An exported snapshot runs only on devices with the same operating system and architecture as the original device. A macOS snapshot also needs a Mac that supports its hardware model.
- An export has the full size of the disk, not only the used part. A snapshot of a sandbox with a 20 GiB disk takes up at least 20 GiB. You pay for the [storage](/guide/accounts-billing/prices) until you delete the snapshot, and for at least 24 hours for each export. For templates that you export, use a small disk.
- The device needs free disk space for a temporary copy during an export or a download.
- Unfinished snapshot exports automatically fail after 7 days, and OwnSand cleans up the uploaded parts.
- An exported snapshot is kept when its device is removed. A local snapshot is lost with its device.

You cannot delete only the exported copy. Delete the snapshot instead.

## Delete snapshots and templates {#delete}

```sh
delino ownsand template delete <template-id>
delino ownsand snapshot delete <snapshot-id>
```

- You cannot delete a snapshot while a template uses it. Delete the template first.
- You cannot delete a snapshot or template while an active warm pool uses it (`an active warm pool references this source`). Delete the warm pool first.
- Deleting a template keeps its snapshot.
- Sandboxes that you created from the snapshot keep running.
- If a device with a copy is offline, it deletes the copy when it reconnects.

OwnSand does not delete old snapshots automatically. They use the device's disk, but they do not count toward its disk limit.

## Update a template

You cannot change a template or its name. Instead, create a sandbox from it, change the sandbox, and make a new snapshot and a new template. A template name is unique in the organization and has at most 100 bytes, so use a new name, such as `node-tools-2`. Give the new ID to any programs that use the template ID.

## Next steps

- [Sandboxes](/guide/ownsand/sandboxes): all create options.
- [SandRun](/guide/sandrun): use a template for runners.
