# Install and update DeliDev

Open [DeliDev releases](https://github.com/delinoio/mono/releases?q=delidev&expanded=true). Choose a published release tagged `@apps/delidev@<version>`. Download the installer and `SHA256SUMS` from that release. [Check the checksum](/guide/getting-started/downloads#check) with the installer filename before opening it.

## Choose a desktop installer

- **macOS:** Choose the `arm64` disk image for Apple silicon or `x64` for Intel. Open the `.dmg`, copy DeliDev to Applications and open the copy. The `.app.tar.gz` archive is for updates. DeliDev needs macOS 13 or later.
- **Windows x64:** Run the installer ending in `setup.exe`. It installs for your user account without administrator rights.
- **Linux x64:** Open the `.deb` or `.rpm` with your package manager. For a standalone copy, download the AppImage, mark it executable in the file properties and open it.

Mobile builds are for internal testing. These desktop files do not install on a phone.

## Update the app

On startup, the macOS app, Windows app and AppImage check for an update, download it and verify the signature. Quit the app to install a verified update and reopen it to run the new version. On macOS, you need write access to both the app and its containing folder. Otherwise install the new disk image by hand.

For Debian and RPM installations, download and check the new package, then install it with the package manager. Check the version in **Settings** after restarting.
