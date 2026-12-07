// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// This file holds the attachment and mount logic of the macOS guest disk
// without a build tag, so that unit tests exercise it on every host. Only
// the macOS build wires it to the real host tools.

// hdiutilPath is the host tool that attaches and detaches the guest disk.
const hdiutilPath = "/usr/bin/hdiutil"

const diskutilPath = "/usr/sbin/diskutil"

// unmountTimeout bounds Data volume cleanup before the whole disk detaches.
const unmountTimeout = 30 * time.Second

// detachTimeout bounds each detach attempt of the guest disk. The detach runs
// on its own context, because the build context is often canceled already
// when the cleanup runs, and a canceled context would leave the disk attached.
const detachTimeout = 30 * time.Second

const attachmentInfoTimeout = 30 * time.Second

// errNoGUIDPartitionTable reports an attached guest disk without a GUID
// partition table, which the macOS installer always creates.
var errNoGUIDPartitionTable = errors.New("imagebuild: the attached guest disk has no GUID partition table")

var errAttachDeviceMissing = errors.New("imagebuild: the attach output of the guest disk names no device")

var errDiskDetachUnconfirmed = errors.New("imagebuild: guest disk detach remains unconfirmed")

// errStagedImageAbsent reports a complete attachment inventory that does not
// list the staged image, so no device of it remains to detach.
var errStagedImageAbsent = errors.New("attached disk inventory does not list the staged image")

// attachmentCheck is the result of an ownership check before a detach command.
type attachmentCheck int

const (
	// attachmentConfirmed means the inventory associates the staged image with the expected device.
	attachmentConfirmed attachmentCheck = iota
	// attachmentAbsent means a complete inventory shows that the staged image is no longer attached.
	attachmentAbsent
	// attachmentUnconfirmed means the inventory failed, is ambiguous or names another device.
	attachmentUnconfirmed
)

// hostRunner runs a host tool and returns its captured standard output, even on failure.
type hostRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// runHostTool is the hostRunner that runs the real tool.
func runHostTool(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// wholeDiskPattern matches the whole-disk device name at the start of a device
// path, for example disk4 in
// /dev/disk4s2.
var wholeDiskPattern = regexp.MustCompile(`/dev/(disk[0-9]+)`)

// attachedWholeDisk returns the whole-disk device (for example disk4) that
// the plist output of `hdiutil attach` names, and whether the output marks it
// with the GUID partition scheme. The parser does not depend on another host
// tool, so a failure to convert the plist cannot hide a successful attach. A
// malformed plist falls back to the first device path in the raw output.
func attachedWholeDisk(out []byte) (whole string, guid bool) {
	plist, _ := readDiskImagePlist(out)
	for _, entity := range plist.array("system-entities") {
		m := wholeDiskPattern.FindStringSubmatch(entity.dict.text("dev-entry"))
		if m == nil {
			continue
		}
		if entity.dict.text("content-hint") == "GUID_partition_scheme" {
			return m[1], true
		}
		if whole == "" {
			whole = m[1]
		}
	}
	if whole == "" {
		if m := wholeDiskPattern.FindSubmatch(out); m != nil {
			whole = string(m[1])
		}
	}
	return whole, false
}

// Recovery requires a complete whole-disk entry. A raw match or a partition
// name is insufficient because the attach command did not succeed.
var wholeDiskEntryPattern = regexp.MustCompile(`^/dev/(disk[0-9]+)$`)

func interruptedAttachDevice(out []byte) string {
	plist, err := readDiskImagePlist(out)
	if err != nil {
		var syntaxErr *xml.SyntaxError
		if !errors.As(err, &syntaxErr) || syntaxErr.Msg != "unexpected EOF" {
			return ""
		}
	}
	var whole string
	for _, entity := range plist.array("system-entities") {
		device := wholeDiskEntryPattern.FindStringSubmatch(entity.dict.text("dev-entry"))
		if device == nil {
			continue
		}
		if whole != "" && whole != device[1] {
			return ""
		}
		whole = device[1]
	}
	return whole
}

func readAttachedDiskInventory(ctx context.Context, run hostRunner) ([]*diskPlistValue, error) {
	ctx, cancel := context.WithTimeout(ctx, attachmentInfoTimeout)
	defer cancel()

	out, err := run(ctx, hdiutilPath, "info", "-plist")
	if err != nil {
		return nil, fmt.Errorf("read the attached disk inventory: %w", err)
	}
	plist, err := readDiskImagePlist(out)
	if err != nil {
		return nil, fmt.Errorf("read the attached disk inventory: %w", err)
	}
	images := plist.array("images")
	if images == nil {
		return nil, errors.New("attached disk inventory has no images array")
	}
	return images, nil
}

func verifyDiskAttachment(run hostRunner, disk, whole string, logger *slog.Logger) bool {
	images, err := readAttachedDiskInventory(context.Background(), run)
	if err != nil {
		logger.Warn("verify the guest disk attachment failed", "device", whole, "error", err)
		return false
	}

	dev := "/dev/" + whole
	var path string
	found := false
	for _, image := range images {
		for _, entity := range image.dict.array("system-entities") {
			if entity.dict.text("dev-entry") != dev {
				continue
			}
			if found {
				return false
			}
			found = true
			path = image.dict.text("image-path")
		}
	}
	if !filepath.IsAbs(path) {
		return false
	}
	// hdiutil may report another path to the same file, such as /private/var
	// for /var, so compare file identity instead of path spelling. A stat
	// failure leaves the attachment unconfirmed.
	stagedInfo, err := os.Stat(disk)
	if err != nil {
		return false
	}
	imageInfo, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(stagedInfo, imageInfo)
}

var inventoryDiskEntryPattern = regexp.MustCompile(`^/dev/(disk[0-9]+)(?:s[0-9]+)*$`)

// findStagedDiskAttachment identifies one whole-disk entry for the staged file.
// Partitions can reveal conflicting ownership, but cannot identify the device to detach.
func findStagedDiskAttachment(run hostRunner, disk string) (string, error) {
	images, err := readAttachedDiskInventory(context.Background(), run)
	if err != nil {
		return "", err
	}
	staged, err := os.Stat(disk)
	if err != nil {
		return "", fmt.Errorf("inspect the staged disk: %w", err)
	}

	var stagedImage *diskPlistValue
	var whole string
	owners := make(map[string]*diskPlistValue)
	for _, image := range images {
		path := image.dict.text("image-path")
		if !filepath.IsAbs(path) {
			return "", errors.New("attached disk inventory has an invalid image path")
		}
		// hdiutil may report another path to the same file, such as /private/var.
		info, err := os.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect an attached disk path: %w", err)
		}
		if err == nil && os.SameFile(staged, info) {
			if stagedImage != nil {
				return "", errors.New("attached disk inventory lists the staged image more than once")
			}
			stagedImage = image
		}

		entities := image.dict.array("system-entities")
		if entities == nil {
			return "", errors.New("attached disk inventory has no system entities array for an image")
		}
		for _, entity := range entities {
			entry := entity.dict.text("dev-entry")
			match := inventoryDiskEntryPattern.FindStringSubmatch(entry)
			if match == nil {
				return "", errors.New("attached disk inventory has an invalid device entry")
			}
			device := match[1]
			if owner, exists := owners[device]; !exists {
				owners[device] = image
			} else if owner != image {
				owners[device] = nil // Multiple images claim this disk or one of its partitions.
			}
			if image == stagedImage && entry == "/dev/"+device {
				if whole != "" {
					return "", errors.New("attached disk inventory lists multiple whole-disk entries for the staged image")
				}
				whole = device
			}
		}
	}
	if stagedImage == nil {
		return "", errStagedImageAbsent
	}
	if whole == "" {
		return "", errors.New("attached disk inventory names no whole-disk device for the staged image")
	}
	if owners[whole] != stagedImage {
		return "", errors.New("attached disk inventory also associates the staged device with another image")
	}
	return whole, nil
}

// checkStagedAttachment runs a fresh bounded inventory lookup and compares the
// result with the device that the attach reported. A diagnostic accompanies
// attachmentUnconfirmed.
func checkStagedAttachment(run hostRunner, disk, whole string, logger *slog.Logger) (attachmentCheck, error) {
	current, err := findStagedDiskAttachment(run, disk)
	switch {
	case errors.Is(err, errStagedImageAbsent):
		return attachmentAbsent, nil
	case err != nil:
		logger.Warn("verify the attached guest disk failed", "device", whole, "error", err)
		return attachmentUnconfirmed, err
	case current != whole:
		err = fmt.Errorf("attached disk inventory associates the staged image with %s, not %s", current, whole)
		logger.Warn("verify the attached guest disk failed", "device", whole, "error", err)
		return attachmentUnconfirmed, err
	}
	return attachmentConfirmed, nil
}

// withAttachedDisk attaches the raw disk image without mounting it, calls use
// with the whole-disk device (for example disk4) and detaches that device
// before it returns. If attach fails after it reports a device or succeeds
// without naming a device, recovery requires an inventory association with
// the staged image. Unconfirmed cleanup lets the caller retain staging.
func withAttachedDisk(ctx context.Context, run hostRunner, disk string, logger *slog.Logger, use func(whole string) error) (err error) {
	out, err := run(ctx, hdiutilPath, "attach", "-imagekey", "diskimage-class=CRawDiskImage", "-nomount", "-plist", disk)
	if err != nil {
		err = fmt.Errorf("imagebuild: attach the guest disk: %w", err)
		if whole := interruptedAttachDevice(out); whole != "" {
			verify := func() bool { return verifyDiskAttachment(run, disk, whole, logger) }
			if verify() {
				if detachErr := detachDisk(run, whole, logger, nil, boolCheck(verify)); detachErr != nil {
					err = errors.Join(err, detachErr)
				}
			}
		}
		return err
	}
	whole, guid := attachedWholeDisk(out)
	if whole == "" {
		recovered, lookupErr := findStagedDiskAttachment(run, disk)
		if lookupErr != nil {
			return errors.Join(errAttachDeviceMissing, fmt.Errorf("%w: %w", errDiskDetachUnconfirmed, lookupErr))
		}
		verify := func() bool {
			current, err := findStagedDiskAttachment(run, disk)
			if err != nil {
				logger.Warn("verify the recovered guest disk attachment failed", "device", recovered, "error", err)
			}
			return err == nil && current == recovered
		}
		if detachErr := detachDisk(run, recovered, logger, nil, boolCheck(verify)); detachErr != nil {
			return errors.Join(errAttachDeviceMissing, detachErr)
		}
		return errAttachDeviceMissing
	}
	defer func() {
		// Another process can reuse the device name after the attach, so each
		// detach attempt first confirms that the device still belongs to the
		// staged image.
		verify := func() (attachmentCheck, error) { return checkStagedAttachment(run, disk, whole, logger) }
		if detachErr := detachDisk(run, whole, logger, verify, verify); detachErr != nil {
			err = errors.Join(err, detachErr)
		}
	}()
	if !guid {
		return errNoGUIDPartitionTable
	}
	return use(whole)
}

// withMountedDataVolume unmounts the volume after use, even if the build
// context was canceled. The deadline lets whole-disk cleanup proceed if
// diskutil stalls.
func withMountedDataVolume(ctx context.Context, run hostRunner, data, mnt string, use func() error) (err error) {
	if err := os.MkdirAll(mnt, 0o700); err != nil {
		return err
	}
	if _, err := run(ctx, diskutilPath, "mount", "-mountPoint", mnt, data); err != nil {
		return fmt.Errorf("imagebuild: mount the guest Data volume: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), unmountTimeout)
		defer cancel()
		if _, unmountErr := run(cleanupCtx, diskutilPath, "unmount", data); unmountErr != nil {
			if ctxErr := cleanupCtx.Err(); ctxErr != nil && !errors.Is(unmountErr, ctxErr) {
				unmountErr = fmt.Errorf("%w: %w", ctxErr, unmountErr)
			}
			err = errors.Join(err, fmt.Errorf("imagebuild: unmount the guest Data volume: %w", unmountErr))
			return
		}
		os.Remove(mnt)
	}()
	return use()
}

// boolCheck adapts a check that only reports whether the device is confirmed.
func boolCheck(verify func() bool) func() (attachmentCheck, error) {
	return func() (attachmentCheck, error) {
		if verify() {
			return attachmentConfirmed, nil
		}
		return attachmentUnconfirmed, errors.New("attachment ownership is unconfirmed")
	}
}

// detachDisk detaches the whole-disk device, and forces the detach when the
// first attempt fails. Each attempt runs on a fresh bounded context that the
// build context cannot cancel. When cleanup relies on inventory, the caller
// passes verifyBeforeDetach and verifyBeforeForce, which run immediately before
// the normal and the forced command. A nil check permits the command. A check
// that finds the image absent skips the command and ends the cleanup without
// error; an unconfirmed check skips it and returns errDiskDetachUnconfirmed.
func detachDisk(run hostRunner, whole string, logger *slog.Logger, verifyBeforeDetach, verifyBeforeForce func() (attachmentCheck, error)) error {
	dev := "/dev/" + whole
	attempt := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), detachTimeout)
		defer cancel()
		_, err := run(ctx, hdiutilPath, args...)
		return err
	}
	if verifyBeforeDetach != nil {
		switch state, cause := verifyBeforeDetach(); state {
		case attachmentAbsent:
			logger.Info("the guest disk is no longer attached; skipping detach", "device", dev)
			return nil
		case attachmentUnconfirmed:
			return fmt.Errorf("%w for %s: %w", errDiskDetachUnconfirmed, dev, cause)
		}
	}
	detachErr := attempt("detach", dev)
	if detachErr == nil {
		return nil
	}
	if verifyBeforeForce != nil {
		switch state, cause := verifyBeforeForce(); state {
		case attachmentAbsent:
			logger.Info("the guest disk is no longer attached; skipping forced detach", "device", dev, "error", detachErr)
			return nil
		case attachmentUnconfirmed:
			return fmt.Errorf("%w for %s: %w: %w", errDiskDetachUnconfirmed, dev, detachErr, cause)
		}
	}
	logger.Warn("detach the guest disk failed; forcing", "device", dev, "error", detachErr)
	if forceErr := attempt("detach", "-force", dev); forceErr != nil {
		return fmt.Errorf("%w for %s: detach: %w; forced detach: %w", errDiskDetachUnconfirmed, dev, detachErr, forceErr)
	}
	return nil
}
