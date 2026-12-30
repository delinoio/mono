// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo && arm64

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Paths of the guest helper in a macOS guest.
const (
	macOSGuestBinary = "/usr/local/libexec/ownsand-guest"
	// macOSGuestLicense holds the license of the guest helper.
	macOSGuestLicense = "/usr/local/share/licenses/ownsand-guest/LICENSE"
	macOSGuestLabel   = "io.delino.ownsand-guest"
	macOSGuestPlist   = "/Library/LaunchDaemons/" + macOSGuestLabel + ".plist"
	macOSGuestLog     = "/var/log/ownsand-guest.log"
)

// macOSGuestDaemon is the launchd daemon of the guest helper. It runs as
// root from the first boot on, before any user exists, and launchd restarts
// it when it exits.
const macOSGuestDaemon = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + macOSGuestLabel + `</string>
  <key>ProgramArguments</key>
  <array>
    <string>` + macOSGuestBinary + `</string>
    <string>--grow-disk</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
    <key>HOME</key>
    <string>/var/root</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardErrorPath</key>
  <string>` + macOSGuestLog + `</string>
</dict>
</plist>
`

// macOSProvisionCommands run in the guest after its first boot: a DHCP
// network service for the guest's network interface (the Setup Assistant,
// which normally creates it, never runs), no sleep, no Spotlight indexing
// and no automatic software updates in sandboxes.
var macOSProvisionCommands = [][]string{
	{"/usr/sbin/networksetup", "-detectnewhardware"},
	{"/bin/sh", "-c", "/usr/sbin/networksetup -listnetworkserviceorder | /usr/bin/grep -q 'Device: en'"},
	{"/usr/bin/pmset", "-a", "sleep", "0", "displaysleep", "0", "disksleep", "0"},
	{"/usr/bin/mdutil", "-a", "-i", "off"},
	{"/usr/bin/defaults", "write", "/Library/Preferences/com.apple.SoftwareUpdate", "AutomaticCheckEnabled", "-bool", "false"},
	{"/usr/bin/defaults", "write", "/Library/Preferences/com.apple.SoftwareUpdate", "AutomaticDownload", "-bool", "false"},
	{"/bin/sync"},
}

// guestOwnerUID and guestOwnerGID own the files and directories that the
// install creates on the guest volume. Tests replace them to run without root.
var guestOwnerUID, guestOwnerGID = 0, 0

// runTool runs a host tool and returns its standard output.
var runTool hostRunner = runHostTool

var openDiskForDetach diskAttachmentOpener = openMacOSDiskAttachment

// plutilPath is the host tool that converts a property list to JSON. Tests
// replace it with a stand-in converter.
var plutilPath = "/usr/bin/plutil"

// plistJSON runs a tool that prints a property list and decodes it as JSON.
func plistJSON(ctx context.Context, v any, name string, args ...string) error {
	out, err := runTool(ctx, name, args...)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, plutilPath, "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(out)
	js, err := cmd.Output()
	if err != nil {
		// A converter that the ending context killed reports only the signal.
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		return fmt.Errorf("plutil: %w", err)
	}
	return json.Unmarshal(js, v)
}

type apfsList struct {
	Containers []struct {
		ContainerReference string `json:"ContainerReference"`
		PhysicalStores     []struct {
			DeviceIdentifier string `json:"DeviceIdentifier"`
		} `json:"PhysicalStores"`
		Volumes []struct {
			DeviceIdentifier string   `json:"DeviceIdentifier"`
			Name             string   `json:"Name"`
			Roles            []string `json:"Roles"`
		} `json:"Volumes"`
	} `json:"Containers"`
}

// dataVolume returns the device of the Data volume of the macOS installation
// on the whole disk device (for example disk8).
func dataVolume(ctx context.Context, wholeDisk string) (string, error) {
	var list apfsList
	if err := plistJSON(ctx, &list, diskutilPath, "apfs", "list", "-plist"); err != nil {
		return "", err
	}
	for _, c := range list.Containers {
		onDisk := false
		for _, s := range c.PhysicalStores {
			if strings.HasPrefix(s.DeviceIdentifier, wholeDisk+"s") {
				onDisk = true
			}
		}
		if !onDisk {
			continue
		}
		for _, v := range c.Volumes {
			for _, role := range v.Roles {
				if role == "Data" {
					return v.DeviceIdentifier, nil
				}
			}
		}
	}
	return "", errors.New("imagebuild: the installed disk has no APFS Data volume")
}

// provisionMacOSDisk installs the guest helper as a launchd daemon on the
// Data volume of the installed disk and marks the Setup Assistant as done,
// so the guest boots without interaction.
func provisionMacOSDisk(ctx context.Context, build, disk, guestBinary string, logger *slog.Logger) error {
	return withAttachedDisk(ctx, runTool, openDiskForDetach, disk, logger, func(whole string) error {
		data, err := dataVolume(ctx, whole)
		if err != nil {
			return err
		}
		mnt := filepath.Join(build, "mnt")
		return withMountedDataVolume(ctx, runTool, data, mnt, func() error {
			if err := installGuestHelper(ctx, mnt, data, guestBinary, logger); err != nil {
				return fmt.Errorf("imagebuild: provision the macOS guest disk: %w", err)
			}
			return nil
		})
	})
}

// installGuestHelper installs the guest helper on the mounted Data volume.
func installGuestHelper(ctx context.Context, mnt, data, guestBinary string, logger *slog.Logger) error {
	// A mounted image ignores file ownership by default; the guest's launchd
	// loads the daemon only when root owns it.
	if _, err := runTool(ctx, diskutilPath, "enableOwnership", data); err != nil {
		return fmt.Errorf("imagebuild: enable ownership on the guest Data volume: %w", err)
	}
	// The install runs as root and does not trust the paths on the volume, so
	// every access goes through this root. It rejects a symbolic link that
	// leads outside the volume, and every absolute one.
	volume, err := os.OpenRoot(mnt)
	if err != nil {
		return fmt.Errorf("imagebuild: open the guest Data volume: %w", err)
	}
	// The open root keeps the volume busy, so close it before the unmount.
	defer volume.Close()
	if err := writeGuestFile(volume, "/private/var/db/.AppleSetupDone", nil, 0o644); err != nil {
		return err
	}
	bin, err := os.Open(guestBinary)
	if err != nil {
		return err
	}
	defer bin.Close()
	content, err := io.ReadAll(bin)
	if err != nil {
		return err
	}
	if err := writeGuestFile(volume, macOSGuestBinary, content, 0o755); err != nil {
		return err
	}
	// The image contains the guest helper, so it carries the helper license.
	if err := writeGuestFile(volume, macOSGuestLicense, guestLicense, 0o644); err != nil {
		return err
	}
	if err := writeGuestFile(volume, macOSGuestPlist, []byte(macOSGuestDaemon), 0o644); err != nil {
		return err
	}
	logger.Info("guest helper and guest helper license installed on the macOS guest disk")
	return nil
}

// writeGuestFile writes a root-owned file at the guest path on the mounted
// Data volume, creating missing directories owned by root.
func writeGuestFile(volume *os.Root, guestPath string, content []byte, mode os.FileMode) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("imagebuild: write %s on the guest disk: %w", guestPath, err)
		}
	}()
	name := strings.TrimPrefix(guestPath, "/")
	// Create the parent directories one by one so that each new one is
	// owned by root with mode 0755.
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		dir := strings.Join(parts[:i], "/")
		if err := volume.Mkdir(dir, 0o755); err == nil {
			if err := volume.Chmod(dir, 0o755); err != nil {
				return err
			}
			if err := volume.Lchown(dir, guestOwnerUID, guestOwnerGID); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	f, err := volume.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := f.Write(content); err != nil {
		return err
	}
	// Change the open file, so that the mode and owner apply to the file
	// that received the content.
	if err := f.Chmod(mode); err != nil {
		return err
	}
	return f.Chown(guestOwnerUID, guestOwnerGID)
}
