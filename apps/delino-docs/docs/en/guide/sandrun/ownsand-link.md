# Use OwnSand devices

SandRun uses the OwnSand devices in the same organization. You do not need to share an OwnSand API key with SandRun.

Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically. Select the organization that owns the devices.

The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

1. Link billing in Delino Accounts and add a device in OwnSand. See the [OwnSand quickstart](/guide/ownsand/quickstart) and [Accounts and billing](/guide/accounts-billing).
2. Open **SandRun** → **Overview**, and check the device pool.

## How SandRun uses the devices

- OwnSand selects the device for each runner. SandRun cannot select a device by name.
- SandRun counts the resources of all sandboxes in the OwnSand organization, including those that people or other programs created. SandRun never deletes sandboxes that it did not create.
- Change device limits and vCPU overcommit in the OwnSand console. SandRun shows them in **Device pool** on the **Overview** page.
- Runner sandboxes are separate from your own. OwnSand does not list them, and members and API keys of the organization cannot run commands in them.

**Warning:** A person with administrator access to a device can read the sandboxes on it, including those of SandRun runners. Give this access only to people who may see all work.

## Next steps

- [Runner images](/guide/sandrun/images)
- [Runner profiles](/guide/sandrun/profiles)
