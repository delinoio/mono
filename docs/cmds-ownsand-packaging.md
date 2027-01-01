# OwnSand system service packages

## Scope

The [OwnSand agent](cmds-ownsand-agent-foundation.md) ships independently of Lino Desktop. A device owner can use the same package with or without Lino. Installing or removing Lino alone leaves the service, its updates, registration and sandboxes intact. Linux keeps the CLI installation.

## Interfaces and security

- On Apple silicon open the signed `ownsand-agent-darwin-arm64.pkg`. The installer runs on the startup volume. To remove the package, run `/Library/PrivilegedHelperTools/io.delino.ownsand-uninstall` as an administrator.
- On Windows run `ownsand-agent-windows-amd64-setup.exe` or `ownsand-agent-windows-arm64-setup.exe` for the native architecture. Select installation or removal, or invoke the same signed package with `--install` or `--uninstall`. UAC grants administration only to the setup process. Linux guests require Hyper-V. Users without it can use Lino for conversation only.
- The OS administrator authorizes installation, repair, adoption and removal. The first installation grants local management to the interactive user (console UID on macOS, desktop shell SID on Windows). An install without a logged-in user fails. The protected `desktop-owner` file in the agent state directory retains the grant across repairs. Changing accounts or organizations requires explicit administrative action.
- Windows setup uses an administrator-only lock to run one installation, repair or removal at a time. If setup reports that another installation may be running, wait for it to finish before retrying. Run older packages on their own because they use a different lock.
- Use the existing launchd job or Windows service, its environment and its state directory. The installer never submits an enrollment token. Registration, sandboxes, images and snapshots stay in place. Windows setup requires the registered command to run `ownsand-service.exe service launch run` from the installation directory. It rejects a direct `run` command or any other unsupported command before it stops or changes the service. The package compares its version with the installed executable, the saved package version, the last agent status and any pending update. It refuses an older package. For a repair, use the same or a later release. Self-updates stay with the agent.
- If repair or removal fails after setup sends a stop request to a running Windows service, setup attempts to restart the service before returning the error. An error before setup sends the stop request does not cause a restart attempt.
- Removal shows affected sandbox IDs and counts of snapshots and images and asks for confirmation before stopping the service. It checks the inventory again before reset. A changed inventory requires a new confirmation. Cancellation keeps the installation and data. Confirmed removal uses the agent's reset checks, removes the service and package files, and does not change the server registration. Removal also deletes regular temporary files that an interrupted setup write left for the service executable, the saved package state directory and the notice files. It keeps every other entry, so the launcher directory stays when an unrelated file or directory is present. If another Windows setup keeps the launcher directory in use after confirmed removal, run removal again when that setup closes to finish cleaning up the directory. If installation failed before registering the service, removal reports that the service is not installed.

## Runtime and language

The setup program uses Go, the agent's store and service packages, the existing Windows API bindings and the operating system's service tools. Privileged processes accept no client-supplied path, principal, enrollment secret or shell command. Apple Installer executes the package's postinstall script. Windows setup embeds the executable and notices at build time.

## Build and test

The [binary release workflow](repository-workflow-contract.md#binary-releases) owns versions, credentials, signatures and publication. It publishes the selected installers as additional assets of the agent release and includes the FSL, Go and third-party notices. A release with only the macOS package still includes the Windows agent executables. The installer records in each signed release have the same platform, URL and SHA-256 fields as executable records. An installer cannot be selected by the agent updater.

Run the packaging and manifest Go tests, build for both Windows architectures and macOS arm64, and check the assembled installer contents. On disposable supported devices test first installation, cancellation of elevation, repeated installation, repair after a missing executable, CLI adoption with a custom state directory, rejection of a stale package after a self-update, reboot, cancellation of removal, and confirmed removal. Check that the service identity and local registration do not change during repair.
