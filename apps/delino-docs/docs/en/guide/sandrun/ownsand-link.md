# OwnSand link

A SandRun organization runs its work on the devices of one OwnSand organization. The OwnSand link connects the two with an OwnSand API key.

An OwnSand organization can link to only one SandRun organization. The two organizations have separate members, so a SandRun member does not need an OwnSand account.

## Before you start

- You must be an owner or admin of the SandRun organization.
- You need an OwnSand organization with at least one device and a billing account. The [OwnSand quickstart](/guide/ownsand/quickstart) explains both.
- An owner or admin of the OwnSand organization must create the API key. All API keys of an OwnSand organization have the same permissions, so there are no permissions to select.

Create a separate key for SandRun, so that you can revoke it without affecting other programs.

## Create the link

1. In the [OwnSand console](https://ownsand.delino.io), open **API keys** and select **Create API key**. Copy the key.
2. Copy the OwnSand organization ID. It is the UUID after `/orgs/` in the address of the OwnSand console.
3. In the [SandRun console](https://sandrun.delino.io), open **Integrations** and select **Link OwnSand**.
4. Enter the **OwnSand organization ID** and the **OwnSand API key**, and select **Link**.

SandRun first tests the key by calling OwnSand. If OwnSand rejects the key, or the key belongs to a different organization, SandRun shows the error and saves nothing.

When the link is **Active**, SandRun starts runners for waiting requests, and the **Overview** page shows the devices.

## States of the link

| State       | Meaning                                                                                             |
| ----------- | --------------------------------------------------------------------------------------------------- |
| **Active**  | SandRun can create sandboxes.                                                                       |
| **Invalid** | OwnSand rejected the saved key, for example because somebody revoked it. SandRun starts no runners. |

When the link is **Invalid**, all pages show the message **Dispatch has stopped**. New and waiting requests stay in the queue until their maximum queue wait ends. Replace the key to continue.

## Replace the API key

Replace the key if it was revoked, when someone who knew it leaves, or on a schedule.

1. Create a new key in the OwnSand console.
2. In the SandRun console, open **Integrations** and select **Replace API key**. Enter the new key and select **Replace key**.
3. Check that the link is **Active**.
4. Revoke the old key in the OwnSand console.

Follow the steps in this order. Running work continues while you replace the key. If you revoke the old key first, commands and file transfers of dev sessions fail until you enter the new key.

Replacing the key does not change the OwnSand organization of the link. To use a different OwnSand organization, remove the link and create a new one.

## Remove the link

**Warning:** This stops all of the organization's work. SandRun ends every queued, starting and running request, and deletes every runner and the saved API key.

1. Open **Integrations** and select **Remove link**. Confirm the action.
2. In the OwnSand console, revoke the API key that SandRun used.

SandRun deletes the sandboxes before it removes the link. If a device is offline, removing the link can fail with a message that deletion is pending. Try again when the device is back online.

Your runner profiles, GitHub installations and agent integrations stay in place. Profiles that use a template keep the template ID of the old OwnSand organization, so change them before you use a new link.

## How SandRun uses the devices

- OwnSand selects the device for each runner. SandRun cannot select a device by name.
- SandRun counts the resources of all sandboxes in the OwnSand organization, including those that people or other programs created. SandRun never deletes sandboxes that it did not create.
- Change device limits and vCPU overcommit in the OwnSand console. SandRun shows them in **Device pool** on the **Overview** page.
- Runner sandboxes have the labels `sandrun.organization-id`, `sandrun.runner-id` and `sandrun.runner-profile-id` in OwnSand.

**Warning:** Members of the OwnSand organization can run commands in every sandbox, including the sandboxes of SandRun runners. Give OwnSand access only to people who may see all work.

## Next steps

- [Runner images](/guide/sandrun/images)
- [Runner profiles](/guide/sandrun/profiles)
