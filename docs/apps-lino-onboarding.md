# Lino Desktop computer setup

## Scope

The setup controller in `apps/lino/src/onboarding/` connects the signed-in user's computer to the independent OwnSand service. It prepares the execution settings that the Lino service uses when the desktop is closed. Only macOS and Windows mount this controller. The mobile apps neither poll device status nor install, enroll or manage OwnSand.

## Runtime and Language

The React frontend calls the generated TypeScript Connect clients over the native unary transport. The native shell owns authentication, installation and local service access. Setup runs only on a user action. Refresh reads device status without changing it.

## Users and Operators

A signed-in user chooses chat, execution, or both. An OwnSand owner or administrator can register a device and change its limits. Only the owner can link a billing account. A computer without a supported hypervisor and a computer registered to another organization can use chat.

## Interfaces and Contracts

- Chat needs no local OwnSand installation. It leaves an existing service and its running jobs alone.
- List organizations with OwnSand access. Delino Console creates the personal organization on sign-in and handles team creation and invitations. Offer the Console root link and a retry even when the list is empty. Retry reads the list again after sign-in. Without saved execution settings, require an explicit selection even for one organization. An owner can have access to a single team. OwnSand does not report the organization kind and shared mode does not support listing members. Warn that other OwnSand members can use the sandboxes. A conflicting local registration or pending enrollment never authorizes a replacement. For saved execution settings, read the active SandRun link with `GetOwnSandLink` before selecting a device pool. Stop if it is missing or invalid. Older settings can name a separate SandRun organization. Use the linked OwnSand organization for billing and devices and keep the saved SandRun organization for profiles, SandCrew credentials and settings.
- Read `GetBillingStatus`. If unlinked, direct the user to Delino Accounts to link the organization. Retry reads the status again. Block setup until OwnSand allows use. Send the user to [Delino Accounts](https://accounts.delino.io) for subscriptions and credit.
- Install or repair the independent package when needed. Reuse a registration in the selected organization. Resume an interrupted enrollment with the original token. If that token is missing or explicitly rejected, ask for one replacement for the same organization and device key. Provision the Linux image through the native shell. For fresh devices with zero limits, apply the agreed limits. Preserve existing limits unless the user changes them. The default is two vCPUs, 4096 MiB of memory and 32 GiB of disk.
- Wait for the device to report the Linux image. Create a short-lived test sandbox with a UUID v7 idempotency key and placement restricted to this device. Confirm that it reaches `RUNNING` and delete it. A lost create response uses the matching request lookup. A maximum lifetime bounds any remaining test sandbox.
- For new execution settings, use the selected organization ID for OwnSand, SandRun and SandCrew. Before checking billing or installing the service, require an active SandRun link to that same OwnSand organization. Allow a retry when the connection becomes available. Team members need access to all three products. Never create an organization, issue an API key or set an OwnSand link during setup. Provision the Linux `lino-assistant` dev session profile with outbound networking and no maximum lifetime. Preserve unrelated profiles and settings. Check that SandCrew allows the profile. Open `https://console.delino.io/orgs/{id}/sandcrew/settings` if there is no user vendor credential. Send only the organization ID, profile ID and vendor to `ConfigureExecution`.
- If SandCrew settings already allow the assistant runner profile, setup can continue without an owner or admin role in SandCrew. Otherwise, setup calls `AllowRunnerProfile` with the organization ID and the assistant runner profile ID. SandCrew adds the profile to the current list, preserving concurrent changes to other profiles and settings. Deploy the SandCrew server with this RPC before releasing a Lino build that calls it.
- Show removal impact before passing the service's confirmation value to uninstall. Cancel leaves the service in place. Pausing changes admission of new work only.
- After a failed background computer status check, keep checking. When the same device and organization respond successfully, restore the previous screen without running setup again. A device or organization mismatch, an unsupported computer or an error from a setup action ends automatic recovery.
- When Lino rejects `GetHome` or `ConfigureExecution` with `RateLimitDetail`, tell the user to wait a moment before using the existing setup retry.

## Storage

The app stores non-secret mode, limits and device selection per Logto subject on this computer. These preferences have no authority. A new session rechecks local service state. SandCrew owns model credentials. Before requesting local enrollment, the app records the selected organization for this user. If the reply is lost, setup binds that intent to the device reported for the same organization on retry. It clears the marker after checking or initializing the limits. The native shell manages pending enrollment credentials.

## Security

The native transport binds each request to a signed-in session, an allowed procedure and a fixed API origin. Only short-lived setup operations receive the values returned by enrollment token creation. Never persist them in the webview. Recheck organization and device identity before local changes. Changing sessions invalidates in-flight work.

## Logging

Show fixed failure codes in the UI. Do not log raw RPC errors, device contents, invitations, enrollment tokens, API keys or vendor credentials.

## Build and Test

Run the Lino app type check and frontend tests. Cover chat-only use, billing, organization isolation, retry, registration reuse, resource limits, test cleanup and execution settings with in-process Connect services. Native acceptance also needs a supported Mac and Windows host, a subscribed account and signed artifacts.

## Dependencies and Integrations

Setup uses the existing OwnSand, SandRun, SandCrew and Lino Connect bindings. The API resources require `ownsand:use`, `sandrun:use`, `sandcrew:use` and `lino:use` respectively.

## Change Triggers

Keep the desktop transport allowlist, the frontend, the service packages and the relevant public API contracts in sync with setup changes.

## References

- [Lino](project-lino.md)
- [Repository defaults](repository-defaults.md)
- [Authentication](repository-auth-contract.md)
- [Billing](repository-billing-contract.md)
- [OwnSand](protos-ownsand-api-contract.md)
- [SandRun](protos-sandrun-api-contract.md)
- [SandCrew](protos-sandcrew-api-contract.md)
