# Snapshots and templates

A snapshot saves the disk of a sandbox. A template gives a snapshot a name. You can create many sandboxes from one snapshot or template, and each one gets its own copy of the disk.

Use them to install tools once and to start each later sandbox with these tools.

## Prepare a template {#prepare}

This example needs a [Linux image with a package manager](/guide/ownsand/larger-linux-image).

1. Create a sandbox, and install your tools:

   ```sh
   ownsand sandbox create --image linux --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 4h
   ownsand sandbox exec <sandbox-id> -- /bin/bash -c 'apt-get update && apt-get install -y nodejs npm'
   ```

2. Remove credentials and data that later users must not get. A snapshot contains all files on the disk.
3. Take the snapshot:

   ```sh
   ownsand snapshot create <sandbox-id>
   ```

   The output has a `snapshot_id` and the state `SNAPSHOT_STATE_CREATING`.

4. Wait until the snapshot is ready. Run this command again until the state is `SNAPSHOT_STATE_READY`:

   ```sh
   ownsand snapshot get <snapshot-id>
   ```

5. Make the template:

   ```sh
   ownsand template create --snapshot <snapshot-id> --name node-tools
   ```

6. Create sandboxes from it. The disk must have at least the size of the snapshot disk.

   ```sh
   ownsand sandbox create --template <template-id> --vcpu 2 --memory 4096 --disk 20 --idle-ttl 1h --max-ttl 8h
   ```

You can then delete the first sandbox. The snapshot stays.

In the console, open the sandbox, and select **Take snapshot**. Then open **Snapshots**. Each ready snapshot has the actions **Export**, **Make template** and **Delete**. The template is in the list **Templates**, and it is a source in the form **Create a sandbox**.

## What a snapshot contains {#contents}

- A snapshot contains the full disk. Programs do not run in a new sandbox from it: the sandbox starts the disk like a computer that you turn on.
- `/tmp`, `/run` and `/dev/shm` of a Linux sandbox are in memory, so a new start does not have their files.
- A running sandbox pauses for a short time while the device copies the disk, and then it continues. Files that a program did not write to the disk yet can be missing. For databases, stop the program first.
- You can take a snapshot of a running or a paused sandbox.

### Memory state

For a sandbox with the network mode `none` on a Linux device or a Mac, the snapshot can also contain the memory. A new sandbox then continues with the running programs. All these conditions must apply:

- The new sandbox runs on the device that took the snapshot.
- It has the same vCPUs, memory and disk size as the snapshot, and the network mode `none`.
- The hypervisor of the device can read the saved memory.

If one of them does not apply, OwnSand starts the disk normally. The field `restore_path` of the sandbox shows what happened: `SANDBOX_RESTORE_PATH_MEMORY_STATE` or `SANDBOX_RESTORE_PATH_DISK_COLD_BOOT`.

**Warning:** The memory can contain passwords and keys of the programs that ran. Treat such a snapshot like a secret.

## Local and exported snapshots {#export}

A new snapshot stays on the device that took it. Only this device can create sandboxes from it. If you need it on other devices, export it. OwnSand then stores a copy in Delino's cloud storage.

1. In the console, open **Snapshots**, and select **Export**. In the CLI:

   ```sh
   ownsand snapshot export <snapshot-id>
   ```

2. Wait until the console shows **Exported**. In the CLI, `export_state` is `SNAPSHOT_EXPORT_STATE_EXPORTED`.
3. Create a sandbox from the snapshot or its template. If the selected device has no copy, it downloads the snapshot first. The sandbox stays in the state creating during the download. The download must end within 2 hours, and before the maximum TTL of the sandbox if it has one.

| Export state           | Meaning                                                                         |
| ---------------------- | ------------------------------------------------------------------------------- |
| **Only on its device** | The snapshot is local                                                           |
| **Exporting**          | The device uploads the snapshot                                                 |
| **Exported**           | The copy is complete                                                            |
| **Export failed**      | The upload stopped, for example because the device was offline. Export it again |

Before you export, consider these points:

- An exported snapshot runs only on devices with the same operating system and architecture as the original device. A macOS snapshot also needs a Mac that supports its hardware model.
- The size of the export is the full size of the disk, not only the used part. A snapshot of a sandbox with a 20 GiB disk stores at least 20 GiB. You pay for the [storage](/guide/accounts-billing/prices) until you delete the snapshot. For templates that you export, use a small disk.
- The device needs free disk space for a temporary copy during an export or a download.
- An exported snapshot stays when its device is removed. A local snapshot is lost with its device.

You cannot delete only the exported copy. Delete the snapshot.

## Delete snapshots and templates {#delete}

```sh
ownsand template delete <template-id>
ownsand snapshot delete <snapshot-id>
```

- You cannot delete a snapshot while a template uses it. Delete the template first.
- The deletion of a template keeps its snapshot.
- Sandboxes that you made from the snapshot keep running.
- If a device with a copy is offline, it deletes the copy when it connects again.

OwnSand does not delete old snapshots automatically. They use the disk of the device, but they do not count toward its disk limit.

## Update a template

You cannot change a template or its name. Create a sandbox from it, change the sandbox, and make a new snapshot and a new template. A template name is unique in the organization and has at most 100 bytes, so use a new name, such as `node-tools-2`. Programs that use the template ID must get the new ID.

## Next steps

- [Sandboxes](/guide/ownsand/sandboxes): all create options.
- [SandRun](/guide/sandrun): use a template for runners.
