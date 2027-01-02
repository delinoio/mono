# Set up a computer

Use **My computer** on macOS or Windows to run tasks, with or without chat. Choose **Chat only** if you cannot run a Linux guest or this computer already belongs to another organization. This choice leaves an existing OwnSand service and its jobs alone. The Linux app has no **My computer**. It offers chat, memories, tasks and briefings, but cannot set up a computer.

## Prepare the organization

1. Sign in to [Delino Console](https://console.delino.io). Choose the organization whose devices should run the work. Other OwnSand members can use that capacity too.
2. Check that you have access to OwnSand, SandRun and SandCrew in that organization. SandRun [uses the organization's OwnSand devices](/guide/sandrun/ownsand-link), so you do not need to connect the two. Setup does not create a team.
3. Ask the owner to [link billing](/guide/accounts-billing#set-up-billing). Check the subscription and positive balance in [Delino Accounts](https://accounts.delino.io). An OwnSand owner or administrator must register the device.

## Test the computer

Select the organization explicitly. Install or repair OwnSand when prompted. Check the limits before accepting them. The defaults for a new device are two vCPUs, 4,096 MiB of memory and 32 GiB of disk. Setup prepares the Linux image and starts a temporary sandbox on this computer. Wait for the test to finish.

Setup uses the `lino-assistant` Linux dev session profile with outbound networking and no maximum lifetime. Setup allows `lino-assistant` in SandCrew automatically if you have permission; otherwise, ask a SandCrew owner or admin to allow it. Connect your own [agent credential](/guide/sandcrew/setup) in SandCrew. If setup stops, check the selected organization, device status, image and profile before retrying. Do not replace an unrelated device registration.

## Pause or remove

Pause the device to prevent new work, not to stop a [specific task](/guide/lino/tasks). Removing Lino leaves OwnSand running by default. Before uninstalling the service, review the affected work and local data, then confirm only if you intend to remove them.
