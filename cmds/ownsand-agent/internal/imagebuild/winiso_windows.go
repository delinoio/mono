// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// The ISO and the Windows image are read with PowerShell (Mount-DiskImage,
// Get-WindowsImage), whose objects have stable property names; dism.exe and
// diskpart.exe print localized text, so the build reads only their exit
// codes. Every path goes to a script through an environment variable, never
// through the script text.

// powershellCommand builds the Windows PowerShell command that runs script
// with env added to the environment.
func powershellCommand(ctx context.Context, script string, env ...string) *exec.Cmd {
	ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command",
		"$ErrorActionPreference = 'Stop'; $ProgressPreference = 'SilentlyContinue'; "+script)
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

// powershell runs script with env added to the environment and returns its
// standard output. Windows PowerShell encodes redirected standard output in
// the console code page, so a script whose output holds text that is not
// ASCII must use powershellUTF8JSON instead.
func powershell(ctx context.Context, script string, env ...string) ([]byte, error) {
	cmd := powershellCommand(ctx, script, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runWindowsCommand(ctx, cmd); err != nil {
		return nil, fmt.Errorf("%w: %s", err, tail(stderr.String(), 2048))
	}
	return stdout.Bytes(), nil
}

// utf8StdoutScript writes the JSON text in $json to standard output as UTF-8
// without a byte order mark. It writes the bytes to the raw standard output
// stream, because Windows PowerShell encodes text written to a redirected
// standard output in the console code page (an OEM code page such as 932,
// 949 or 850 on a localized host), which turns a localized edition name into
// text that is not valid UTF-8. The raw-stream write does not depend on
// [Console]::OutputEncoding or the console code page, and it works whether or
// not a console is attached to the process.
const utf8StdoutScript = `$bytes = (New-Object System.Text.UTF8Encoding($false)).GetBytes([string]$json); ` +
	`$stdout = [Console]::OpenStandardOutput(); $stdout.Write($bytes, 0, $bytes.Length); $stdout.Flush()`

// utf8JSONScript returns the script that runs the pipeline, which must end in
// ConvertTo-Json, and writes its JSON text to standard output as UTF-8.
func utf8JSONScript(pipeline string) string {
	return "$json = " + pipeline + "; " + utf8StdoutScript
}

// powershellUTF8JSON runs the pipeline, which must end in ConvertTo-Json,
// and returns its JSON text as UTF-8 whatever the console code page is. The
// reads of Windows image metadata use it, because the image names are
// localized.
func powershellUTF8JSON(ctx context.Context, pipeline string, env ...string) ([]byte, error) {
	return powershell(ctx, utf8JSONScript(pipeline), env...)
}

// mountISO attaches the ISO read-only, or uses it where it is attached
// already; see mountISOWith.
func mountISO(ctx context.Context, path string, logger *slog.Logger) (*mountedISO, error) {
	return mountISOWith(ctx, path, powershell, lockWindowsISO, isoSettle{timeout: isoSettleTimeout, interval: isoSettleInterval, logger: logger})
}

// installImage returns sources\install.wim or sources\install.esd of the
// mounted ISO.
func (m *mountedISO) installImage() (string, error) {
	for _, name := range []string{"install.wim", "install.esd"} {
		p := filepath.Join(m.Root, "sources", name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("imagebuild: the ISO has no sources\\install.wim or sources\\install.esd; is it a Windows installation ISO?")
}

// wimImage is one image of a Windows image file.
type wimImage struct {
	Index int    `json:"ImageIndex"`
	Name  string `json:"ImageName"`
}

// wimDetails are the properties of the selected image.
type wimDetails struct {
	Name             string   `json:"ImageName"`
	InstallationType string   `json:"InstallationType"`
	Architecture     int      `json:"Architecture"`
	Version          string   `json:"Version"`
	Languages        []string `json:"Languages"`
	DefaultLanguage  int      `json:"DefaultLanguageIndex"`
}

// archAMD64 is the Architecture value of an x64 image (PROCESSOR_ARCHITECTURE_AMD64).
const archAMD64 = 9

// listImagesPipeline reads the index and name of every image of the file in
// OWNSAND_WIM.
const listImagesPipeline = `@(Get-WindowsImage -ImagePath $env:OWNSAND_WIM | Select-Object ImageIndex, ImageName) | ConvertTo-Json -Compress`

// imageDetailsPipeline reads the properties of the image OWNSAND_INDEX of the
// file in OWNSAND_WIM.
const imageDetailsPipeline = `Get-WindowsImage -ImagePath $env:OWNSAND_WIM -Index ([int]$env:OWNSAND_INDEX) | Select-Object ImageName, InstallationType, Architecture, Version, Languages, DefaultLanguageIndex | ConvertTo-Json -Compress`

// listImages lists the images of a WIM or ESD file.
func listImages(ctx context.Context, wim string) ([]wimImage, error) {
	out, err := powershellUTF8JSON(ctx, listImagesPipeline, "OWNSAND_WIM="+wim)
	if err != nil {
		return nil, fmt.Errorf("imagebuild: list the Windows images: %w", err)
	}
	return parseImageList(out)
}

// parseImageList parses the JSON of listImages; ConvertTo-Json writes a
// single image as an object, not an array.
func parseImageList(out []byte) ([]wimImage, error) {
	out = bytes.TrimSpace(out)
	var list []wimImage
	if len(out) > 0 && out[0] == '{' {
		var one wimImage
		if err := json.Unmarshal(out, &one); err != nil {
			return nil, err
		}
		list = append(list, one)
	} else if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("imagebuild: unexpected image list %q", tail(string(out), 256))
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("imagebuild: the Windows image file holds no image")
	}
	return list, nil
}

// imageDetails reads the properties of one image.
func imageDetails(ctx context.Context, wim string, index int) (wimDetails, error) {
	out, err := powershellUTF8JSON(ctx, imageDetailsPipeline,
		"OWNSAND_WIM="+wim, "OWNSAND_INDEX="+strconv.Itoa(index))
	if err != nil {
		return wimDetails{}, fmt.Errorf("imagebuild: read the Windows image: %w", err)
	}
	var d wimDetails
	if err := json.Unmarshal(bytes.TrimSpace(out), &d); err != nil {
		return wimDetails{}, fmt.Errorf("imagebuild: unexpected image details %q", tail(string(out), 256))
	}
	return d, nil
}

// language returns the default language of the image.
func (d wimDetails) language() string {
	if d.DefaultLanguage >= 0 && d.DefaultLanguage < len(d.Languages) {
		return d.Languages[d.DefaultLanguage]
	}
	if len(d.Languages) > 0 {
		return d.Languages[0]
	}
	return "en-US"
}

// selectEdition picks the image of --edition: empty selects index 1, a
// number selects that index, and other text selects the image with exactly
// that name (case-insensitive when no name matches exactly).
func selectEdition(list []wimImage, edition string) (wimImage, error) {
	edition = strings.TrimSpace(edition)
	if edition == "" {
		edition = "1"
	}
	if n, err := strconv.Atoi(edition); err == nil {
		for _, im := range list {
			if im.Index == n {
				return im, nil
			}
		}
		return wimImage{}, fmt.Errorf("imagebuild: the ISO has no image with index %d; %s", n, describeImages(list))
	}
	for _, im := range list {
		if im.Name == edition {
			return im, nil
		}
	}
	var found []wimImage
	for _, im := range list {
		if strings.EqualFold(im.Name, edition) {
			found = append(found, im)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		parts := make([]string, len(found))
		for i, im := range found {
			parts[i] = fmt.Sprintf("%d: %s", im.Index, im.Name)
		}
		return wimImage{}, fmt.Errorf("imagebuild: multiple images in the ISO match the name %q ignoring case (%s); pass --edition with an index or an exact name", edition, strings.Join(parts, ", "))
	}
	return wimImage{}, fmt.Errorf("imagebuild: the ISO has no image named %q; %s", edition, describeImages(list))
}

func describeImages(list []wimImage) string {
	parts := make([]string, len(list))
	for i, im := range list {
		parts[i] = fmt.Sprintf("%d: %s", im.Index, im.Name)
	}
	return "pass --edition with one of " + strings.Join(parts, ", ")
}

// windowsServer2025Build is the first Windows build of Windows Server 2025
// (10.0.26100).
const windowsServer2025Build = 26100

// The memory minimums of a Server Core guest before and from Windows Server
// 2025.
const (
	serverCoreMinimumMemoryMiB     = 1024
	serverCore2025MinimumMemoryMiB = 2048
)

// guestMinimums returns the smallest vCPU count and memory of a guest of
// the installation type and the WIM version (for example "10.0.26100.1742")
// from Microsoft's minimum system requirements: Windows 11 needs 2 cores and
// 4 GB, Windows Server with Desktop Experience 2 GB, and Server Core 1 GB
// before Windows Server 2025 but 2 GB from it (Microsoft Learn, "Hardware
// requirements for Windows Server", Server Core row of the 2025 version).
// A Server Core image whose version has no parseable build number keeps the
// older 1 GB minimum and logs the version.
func guestMinimums(logger *slog.Logger, installationType, version string) (cpus int32, memoryMiB int64) {
	switch strings.ToLower(installationType) {
	case "client":
		return 2, 4096
	case "server core":
		build, ok := wimBuildNumber(version)
		if !ok {
			logger.Warn("the Windows image version has no build number; using the Server Core minimum before Windows Server 2025",
				"version", version, "memory_mib", serverCoreMinimumMemoryMiB)
			return 1, serverCoreMinimumMemoryMiB
		}
		if build >= windowsServer2025Build {
			return 1, serverCore2025MinimumMemoryMiB
		}
		return 1, serverCoreMinimumMemoryMiB
	}
	return 1, 2048
}

// wimBuildNumber returns the build number, the third field, of a WIM version
// such as "10.0.26100" or "10.0.26100.1742".
func wimBuildNumber(version string) (int, bool) {
	fields := strings.Split(strings.TrimSpace(version), ".")
	if len(fields) < 3 {
		return 0, false
	}
	build, err := strconv.Atoi(fields[2])
	if err != nil || build < 0 {
		return 0, false
	}
	return build, true
}
