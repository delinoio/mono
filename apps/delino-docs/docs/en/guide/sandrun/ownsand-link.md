# Use OwnSand devices

SandRun uses the OwnSand devices in the same organization. You do not need to share an OwnSand API key with SandRun.

Sign in to [Delino Console](https://console.delino.io). Delino creates your personal organization automatically. Select the organization that owns the devices.

The owner has admin access to every product. For everyone else, including organization admins, the owner grants access to each product under **Settings** → **Permissions**.

1. [OwnSand](/guide/ownsand/quickstart) → [Billing](/guide/accounts-billing)
2. **SandRun** → **Overview**. Check the device pool.

## How SandRun uses the devices

- OwnSand selects the device for each runner. SandRun cannot select a device by name.
- SandRun counts the resources of all sandboxes in the OwnSand organization, including those that people or other programs created. SandRun never deletes sandboxes that it did not create.
- Change device limits and vCPU overcommit in the OwnSand console. SandRun shows them in **Device pool** on the **Overview** page.
- Runner sandboxes have the labels `sandrun.organization-id`, `sandrun.runner-id` and `sandrun.runner-profile-id` in OwnSand.

**Warning:** Members of the OwnSand organization can run commands in every sandbox, including the sandboxes of SandRun runners. Give OwnSand access only to people who may see all work.

## Next steps

- [Runner images](/guide/sandrun/images)
- [Runner profiles](/guide/sandrun/profiles)
