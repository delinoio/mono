// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

const (
	// cleanupTimeout bounds guest cleanup for sync and directory downloads.
	cleanupTimeout = 30 * time.Second
	// guestExecRecoveryWait bounds the wait for a terminal result after a
	// guest command loses its exec stream.
	guestExecRecoveryWait = 30 * time.Second
)

// The guest commands of sync and download. Every command gets its paths
// and options through environment variables of the exec request, never
// inside the command text, so that no path needs quoting for a shell. The
// docs/packages-sandrun-sdk-foundation.md contract records these commands.
//
// Linux and macOS guests run POSIX sh scripts with `sh -c <script> sandrun`.
// Windows guests run Windows PowerShell 5.1 scripts with
// `powershell.exe -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass
// -EncodedCommand <base64 UTF-16LE script>`, because the encoded command
// contains only base64 characters, so it survives every Windows command line
// quoting rule, and use the tar.exe of Windows 10 and later.

// Environment variable names of the guest commands.
const (
	guestEnvLock           = "SANDRUN_SYNC_LOCK"
	guestEnvForce          = "SANDRUN_SYNC_FORCE"
	guestEnvWorkspace      = "SANDRUN_SYNC_WORKSPACE"
	guestEnvStaleManifest  = "SANDRUN_SYNC_STALE_MANIFEST"
	guestEnvPendingUpdates = "SANDRUN_SYNC_PENDING_UPDATES"
	guestEnvArchive        = "SANDRUN_SYNC_ARCHIVE"
	guestEnvNewArchive     = "SANDRUN_SYNC_NEW_ARCHIVE"
	guestEnvStage          = "SANDRUN_SYNC_STAGE"
	guestEnvNewFiles       = "SANDRUN_SYNC_NEW_FILES"
	guestEnvRecoverFiles   = "SANDRUN_SYNC_RECOVER_FILES"
	guestEnvCreatedFiles   = "SANDRUN_SYNC_CREATED_FILES"
	guestEnvDeletes        = "SANDRUN_SYNC_DELETE_LIST"
	guestEnvReplaceFiles   = "SANDRUN_SYNC_REPLACE_FILE_LIST"
	guestEnvAliasReplace   = "SANDRUN_SYNC_REPLACE_ALIAS_LIST"
	guestEnvPrunes         = "SANDRUN_SYNC_PRUNE_LIST"
	guestEnvAliasPrunes    = "SANDRUN_SYNC_PRUNE_ALIAS_LIST"
	guestEnvLinks          = "SANDRUN_SYNC_LINK_LIST"
	guestEnvPath           = "SANDRUN_DOWNLOAD_PATH"
	guestEnvDLArchive      = "SANDRUN_DOWNLOAD_ARCHIVE"
)

// exitLocked is the exit code of the lock command when the lock exists.
const exitLocked = 75

// exitWorkspaceMissing means the lock was acquired but the workspace is missing.
const exitWorkspaceMissing = 76

// exitPendingCleanupFailed is the sync cleanup exit status bit for a
// failure to remove the pending update list. Bit 1 covers other cleanup.
const exitPendingCleanupFailed = 2

// exitNotFound is the exit code of the download probe for a missing path.
const exitNotFound = 66

// linkFailedPrefix starts each stdout line of the Windows apply command for
// a symbolic link that the guest could not create.
const linkFailedPrefix = "SANDRUN-LINK-FAILED "

const recoveredFilesPrefix = "SANDRUN-RECOVERED "

// Both commands check the parent chain before inspecting or changing a file.
// With the create option, missing directories are allowed and created later.
const posixSyncParents = `
  safe_parent() {
    d=$1
    while [ "$d" != . ]; do
      if [ -L "$d" ] || { [ ! -d "$d" ] && { [ "$2" != create ] || [ -e "$d" ]; }; }; then
        return 1
      fi
      d=${d%/*}
    done
  }
  owned_file() {
    [ ! -L "$1" ] && [ -f "$1" ] && [ ! -L "$2" ] && [ -f "$2" ] && [ "$1" -ef "$2" ]
  }
`

// The marker distinguishes the recovery directory from a pre-existing
// sibling with the same name. Cleanup never traverses a replacement symlink.
const posixCreatedFilesDir = `
is_created_files_dir() {
  [ ! -L "$1" ] && [ -d "$1" ] && [ ! -L "$1/.sandrun-owned" ] && [ -f "$1/.sandrun-owned" ]
}
`

// posixScripts are the sh scripts of Linux and macOS guests.
var posixScripts = map[guestOp]string{
	opLock: `if [ "$SANDRUN_SYNC_FORCE" = 1 ]; then rm -rf "$SANDRUN_SYNC_LOCK" || exit 1; fi
if mkdir "$SANDRUN_SYNC_LOCK"; then
  if [ -d "$SANDRUN_SYNC_WORKSPACE" ]; then exit 0; fi
  exit 76
fi
if [ -e "$SANDRUN_SYNC_LOCK" ]; then exit 75; fi
exit 1`,
	opApply: `set -e
if [ -n "$SANDRUN_SYNC_STALE_MANIFEST" ]; then rm -f "$SANDRUN_SYNC_STALE_MANIFEST"; fi
mkdir -p "$SANDRUN_SYNC_WORKSPACE"
cd "$SANDRUN_SYNC_WORKSPACE"` + posixCreatedFilesDir + `
if [ -n "$SANDRUN_SYNC_RECOVER_FILES" ]; then
  recovered=
  if is_created_files_dir "$SANDRUN_SYNC_CREATED_FILES"; then
    recovered=$(xargs -0 -n 32 sh -c '` + posixSyncParents + `
      while [ "$#" -gt 0 ]; do
        [ "$#" -ge 2 ] || exit 255
        p=./$1 witness=$SANDRUN_SYNC_CREATED_FILES/$2
        if safe_parent "${p%/*}" existing && owned_file "$p" "$witness"; then
          rm -- "$p" || exit 255
          printf .
        fi
        shift 2
      done' sandrun < "$SANDRUN_SYNC_RECOVER_FILES")
  fi
  printf "SANDRUN-RECOVERED %s\n" "${#recovered}"
fi
if [ -n "$SANDRUN_SYNC_DELETE_LIST" ]; then xargs -0 rm -f -- < "$SANDRUN_SYNC_DELETE_LIST"; fi
if [ -n "$SANDRUN_SYNC_REPLACE_ALIAS_LIST" ]; then
  # Apple xargs with -0 and -x splits records even with -n 2.
  xargs -0 -n 2 sh -c '
    [ "$#" -eq 2 ] || exit 255
    old=$1 incoming=$2
    if [ ! -L "$old" ] && [ ! -L "$incoming" ] && [ -d "$old" ] && [ "$old" -ef "$incoming" ]; then
      exit 0
    fi
    rm -f -- "$old"' sandrun < "$SANDRUN_SYNC_REPLACE_ALIAS_LIST"
fi
if [ -n "$SANDRUN_SYNC_REPLACE_FILE_LIST" ]; then
  xargs -0 sh -c 'for p do
    if [ ! -L "$p" ] && [ -d "$p" ]; then continue; fi
    rm -f -- "$p" || exit 1
  done' sandrun < "$SANDRUN_SYNC_REPLACE_FILE_LIST"
fi
if [ -n "$SANDRUN_SYNC_PRUNE_LIST" ]; then xargs -0 sh -c 'for d do if [ -d "$d" ] && [ ! -L "$d" ]; then rmdir -- "$d" || exit 1; fi; done' sandrun < "$SANDRUN_SYNC_PRUNE_LIST"; fi
if [ -n "$SANDRUN_SYNC_PRUNE_ALIAS_LIST" ]; then
  # With -0 and -x, Apple xargs passes one path per invocation even with -n 3.
  xargs -0 -n 3 sh -c '
    [ "$#" -eq 3 ] || exit 255
    old=$1 incoming=$2 d=$3
    if [ ! -L "$old" ] && [ ! -L "$incoming" ] && [ -d "$old" ] && [ "$old" -ef "$incoming" ]; then
      if [ -d "$d" ] && [ ! -L "$d" ]; then rmdir -- "$d" || exit 255; fi
    fi' sandrun < "$SANDRUN_SYNC_PRUNE_ALIAS_LIST"
fi
extract_sync_archive() {
  # GNU tar otherwise applies archive parent metadata to existing directories.
  tar_version=$(LC_ALL=C tar --version 2>/dev/null) || tar_version=
  case "$tar_version" in
    "tar (GNU tar) "*) tar --no-overwrite-dir -x -m -o -f "$1" ;;
    *) tar -x -m -o -f "$1" ;;
  esac
}
if [ -n "$SANDRUN_SYNC_ARCHIVE" ]; then extract_sync_archive "$SANDRUN_SYNC_ARCHIVE"; fi
if [ -n "$SANDRUN_SYNC_NEW_ARCHIVE" ]; then
  (umask 077; mkdir "$SANDRUN_SYNC_STAGE")
  if ! is_created_files_dir "$SANDRUN_SYNC_CREATED_FILES"; then
    (
      umask 077
      dir=$SANDRUN_SYNC_CREATED_FILES
      # An interrupted first apply can leave an empty directory before the marker.
      if [ -e "$dir" ] || [ -L "$dir" ]; then
        [ ! -L "$dir" ] && [ -d "$dir" ] && [ -r "$dir" ] && [ -x "$dir" ] || exit 1
        for entry in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
          if [ -e "$entry" ] || [ -L "$entry" ]; then
            printf "Sync evidence path already exists: %s\n" "$dir" >&2
            exit 1
          fi
        done
      else
        mkdir "$dir" || exit 1
      fi
      set -C
      : > "$dir/.sandrun-owned"
    )
  fi
  (cd "$SANDRUN_SYNC_STAGE"; extract_sync_archive "$SANDRUN_SYNC_NEW_ARCHIVE")
  xargs -0 -n 32 sh -c '` + posixSyncParents + `
    while [ "$#" -gt 0 ]; do
      [ "$#" -ge 2 ] || exit 255
      p=./$1 witness=$SANDRUN_SYNC_CREATED_FILES/$2 staged=$SANDRUN_SYNC_STAGE/$1
      parent=${p%/*}
      if ! safe_parent "$parent" create; then
        printf "Cannot install sync file through non-directory or symbolic link: %s\n" "$parent" >&2
        exit 255
      fi
      if [ ! -d "$parent" ]; then (umask 022; mkdir -p -- "$parent") || exit 255; fi
      if owned_file "$p" "$witness"; then rm -- "$p" || exit 255; fi
      if [ -e "$p" ] || [ -L "$p" ]; then
        if [ ! -L "$p" ] && [ -d "$p" ]; then rmdir -- "$p" || exit 255; fi
        mv -f -- "$staged" "$parent/" || exit 255
      else
        # Keep a hard link outside the workspace before publishing the file.
        # ln targets the parent with the staged basename, so it fails if a
        # file or directory appears at the destination before the link.
        if [ -e "$witness" ] || [ -L "$witness" ]; then rm -- "$witness" || exit 255; fi
        ln -- "$staged" "$witness" && ln -- "$staged" "$parent/" || exit 255
      fi
      shift 2
    done' sandrun < "$SANDRUN_SYNC_NEW_FILES"
fi`,
	opCleanup: `status=0` + posixCreatedFilesDir + `
for f in "$SANDRUN_SYNC_ARCHIVE" "$SANDRUN_SYNC_NEW_ARCHIVE" "$SANDRUN_SYNC_NEW_FILES" "$SANDRUN_SYNC_RECOVER_FILES" "$SANDRUN_SYNC_DELETE_LIST" "$SANDRUN_SYNC_REPLACE_FILE_LIST" "$SANDRUN_SYNC_REPLACE_ALIAS_LIST" "$SANDRUN_SYNC_PRUNE_LIST" "$SANDRUN_SYNC_PRUNE_ALIAS_LIST"; do
  if [ -n "$f" ]; then rm -f "$f" || status=1; fi
done
if [ -n "$SANDRUN_SYNC_STAGE" ]; then rm -rf "$SANDRUN_SYNC_STAGE" || status=1; fi
if [ -n "$SANDRUN_SYNC_CREATED_FILES" ] && is_created_files_dir "$SANDRUN_SYNC_CREATED_FILES"; then
  rm -rf "$SANDRUN_SYNC_CREATED_FILES" || status=$((status | 2))
fi
if [ -n "$SANDRUN_SYNC_PENDING_UPDATES" ] && [ $((status & 2)) -eq 0 ]; then rm -f "$SANDRUN_SYNC_PENDING_UPDATES" || status=$((status | 2)); fi
if [ -n "$SANDRUN_SYNC_LOCK" ]; then rm -rf "$SANDRUN_SYNC_LOCK" || status=$((status | 1)); fi
exit "$status"`,
	opProbe: `p="$SANDRUN_DOWNLOAD_PATH"
if [ -d "$p" ]; then
  tar -c -f "$SANDRUN_DOWNLOAD_ARCHIVE" -C "$p" . || exit 1
  kind=dir
  p="$SANDRUN_DOWNLOAD_ARCHIVE"
elif [ -f "$p" ]; then
  kind=file
else
  exit 66
fi
size=$(wc -c < "$p") || exit 1
printf '%s %s\n' "$kind" "$size"`,
	opRemoveArchive: `rm -f "$SANDRUN_DOWNLOAD_ARCHIVE"`,
}

const windowsCreatedFilesDir = `
function Test-CreatedFilesDir($path) {
  if (!$path) { return $false }
  $dir = Get-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
  if (!$dir -or !$dir.PSIsContainer -or ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) { return $false }
  $marker = Get-Item -LiteralPath (Join-Path $path '.sandrun-owned') -Force -ErrorAction SilentlyContinue
  return ($marker -and !$marker.PSIsContainer -and ($marker.Attributes -band [IO.FileAttributes]::ReparsePoint) -eq 0)
}
`

// windowsScripts are the PowerShell scripts of Windows guests.
var windowsScripts = map[guestOp]string{
	// cmd.exe mkdir calls CreateDirectoryW, which fails when the directory
	// exists, so the check and the creation are one step. The
	// %SANDRUN_SYNC_LOCK% reference is expanded by cmd.exe inside quotes.
	// Disable command extensions so mkdir cannot create missing parents.
	opLock: `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$l = $env:SANDRUN_SYNC_LOCK
if ($env:SANDRUN_SYNC_FORCE -eq '1' -and (Test-Path -LiteralPath $l)) { Remove-Item -LiteralPath $l -Recurse -Force }
& cmd.exe /d /e:off /c 'mkdir "%SANDRUN_SYNC_LOCK%" 2>nul'
if ($LASTEXITCODE -eq 0) {
  if (Test-Path -LiteralPath $env:SANDRUN_SYNC_WORKSPACE -PathType Container) { exit 0 }
  exit 76
}
if (Test-Path -LiteralPath $l) { exit 75 }
exit 1`,
	opApply: `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$ws = $env:SANDRUN_SYNC_WORKSPACE` + windowsCreatedFilesDir + `
if ($env:SANDRUN_SYNC_STALE_MANIFEST) { [System.IO.File]::Delete($env:SANDRUN_SYNC_STALE_MANIFEST) }
[System.IO.Directory]::CreateDirectory($ws) | Out-Null
if ($env:SANDRUN_SYNC_REPLACE_ALIAS_LIST -or $env:SANDRUN_SYNC_PRUNE_ALIAS_LIST -or
    $env:SANDRUN_SYNC_NEW_FILES -or $env:SANDRUN_SYNC_RECOVER_FILES) {
  Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class SandRunFileIdentity {
    [StructLayout(LayoutKind.Sequential)]
    public struct FileInformation {
        public FileAttributes Attributes;
        public System.Runtime.InteropServices.ComTypes.FILETIME CreationTime, LastAccessTime, LastWriteTime;
        public uint VolumeSerial, SizeHigh, SizeLow, LinkCount, IndexHigh, IndexLow;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    private static extern SafeFileHandle CreateFileW(string path, uint access, FileShare share,
        IntPtr security, FileMode mode, uint flags, IntPtr template);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetFileInformationByHandle(SafeFileHandle handle, out FileInformation info);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    private static extern bool CreateHardLinkW(string path, string existingPath, IntPtr reserved);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    private static extern bool MoveFileExW(string existingPath, string path, uint flags);

    public static void Link(string path, string source) {
        if (!CreateHardLinkW(path, source, IntPtr.Zero)) throw new Win32Exception(Marshal.GetLastWin32Error());
    }

    public static void Replace(string path, string source) {
        const uint replaceExisting = 1;
        if (!MoveFileExW(source, path, replaceExisting)) throw new Win32Exception(Marshal.GetLastWin32Error());
    }

    public static FileAttributes? Attributes(string path) {
        try {
            return File.GetAttributes(path);
        } catch (FileNotFoundException) {
            return null;
        } catch (DirectoryNotFoundException) {
            return null;
        }
    }

    private const FileAttributes Kind = FileAttributes.Directory | FileAttributes.ReparsePoint | FileAttributes.Device;

    public static bool SafeParents(string workspace, string relativePath, bool create) {
        string[] parts = relativePath.Split('\\');
        string path = workspace;
        for (int i = 0; i < parts.Length - 1; i++) {
            path = Path.Combine(path, parts[i]);
            FileAttributes? attributes = Attributes(path);
            if (!attributes.HasValue) return create;
            if ((attributes.Value & Kind) != FileAttributes.Directory) return false;
        }
        return true;
    }

    public static string Read(string workspace, string relativePath) {
        if (!SafeParents(workspace, relativePath, false)) return null;
        return Identity(Path.Combine(workspace, relativePath), FileAttributes.Directory);
    }

    public static bool Owns(string path, string witness) {
        string identity = Identity(witness, 0);
        return identity != null && identity == Identity(path, 0);
    }

    private static string Identity(string path, FileAttributes kind) {
        const uint backupSemantics = 0x02000000, openReparsePoint = 0x00200000;
        using (SafeFileHandle handle = CreateFileW(path, 0, FileShare.ReadWrite | FileShare.Delete,
                IntPtr.Zero, FileMode.Open, backupSemantics | openReparsePoint, IntPtr.Zero)) {
            if (handle.IsInvalid) {
                int error = Marshal.GetLastWin32Error();
                const int fileNotFound = 2, pathNotFound = 3, notADirectory = 267;
                if (error == fileNotFound || error == pathNotFound || error == notADirectory) return null;
                throw new Win32Exception(error);
            }
            FileInformation info;
            if (!GetFileInformationByHandle(handle, out info)) throw new Win32Exception(Marshal.GetLastWin32Error());
            if ((info.Attributes & Kind) != kind) return null;
            return String.Format("{0}:{1}:{2}", info.VolumeSerial, info.IndexHigh, info.IndexLow);
        }
    }
}
'@
}
function Read-SyncFilePairs($list) {
  $paths = [System.IO.File]::ReadAllLines($list, [System.Text.Encoding]::UTF8)
  if ($paths.Length % 2 -ne 0 -or $paths -contains '') { throw 'Incomplete sync file record' }
  return ,$paths
}
$created = $env:SANDRUN_SYNC_CREATED_FILES
if ($env:SANDRUN_SYNC_RECOVER_FILES) {
  $recovered = 0
  if (Test-CreatedFilesDir $created) {
    $paths = Read-SyncFilePairs $env:SANDRUN_SYNC_RECOVER_FILES
    for ($i = 0; $i -lt $paths.Length; $i += 2) {
      $p = $paths[$i]
      if (![SandRunFileIdentity]::SafeParents($ws, $p, $false)) { continue }
      $target = Join-Path $ws $p
      $witness = Join-Path $created $paths[$i+1]
      if ([SandRunFileIdentity]::Owns($target, $witness)) {
        [IO.File]::Delete($target)
        $recovered++
      }
    }
  }
  [Console]::Out.WriteLine('SANDRUN-RECOVERED ' + $recovered)
}
if ($env:SANDRUN_SYNC_DELETE_LIST) {
  foreach ($p in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_DELETE_LIST, [System.Text.Encoding]::UTF8)) {
    if ($p -eq '') { continue }
    $t = Join-Path $ws $p
    if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Force }
  }
}
function Remove-ReplacedFile($p, $incoming) {
  $t = Join-Path $ws $p
  try {
    $item = Get-Item -LiteralPath $t -Force
  } catch [System.Management.Automation.ItemNotFoundException] {
    return
  }
  if ($item.Attributes -band [System.IO.FileAttributes]::Directory) {
    # Unlink directory reparse points without recursing into their targets.
    if ($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) {
      [System.IO.Directory]::Delete($t)
    } elseif ($incoming) {
      $old = [SandRunFileIdentity]::Read($ws, $p)
      if ($null -eq $old -or $old -ne [SandRunFileIdentity]::Read($ws, $incoming)) {
        # Distinct directories still use strict, nonrecursive deletion.
        [System.IO.Directory]::Delete($t)
      }
    }
  } else {
    Remove-Item -LiteralPath $t -Force
  }
}
if ($env:SANDRUN_SYNC_REPLACE_ALIAS_LIST) {
  $paths = [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_REPLACE_ALIAS_LIST, [System.Text.Encoding]::UTF8)
  if ($paths.Length % 2 -ne 0 -or $paths -contains '') { throw 'Incomplete sync alias replacement record' }
  for ($i = 0; $i -lt $paths.Length; $i += 2) {
    Remove-ReplacedFile $paths[$i] $paths[$i+1]
  }
}
if ($env:SANDRUN_SYNC_REPLACE_FILE_LIST) {
  foreach ($p in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_REPLACE_FILE_LIST, [System.Text.Encoding]::UTF8)) {
    if ($p -eq '') { continue }
    Remove-ReplacedFile $p
  }
}
if ($env:SANDRUN_SYNC_PRUNE_LIST) {
  foreach ($p in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_PRUNE_LIST, [System.Text.Encoding]::UTF8)) {
    if ($p -eq '') { continue }
    $t = Join-Path $ws $p
    if (Test-Path -LiteralPath $t -PathType Container) { [System.IO.Directory]::Delete($t) }
  }
}
if ($env:SANDRUN_SYNC_PRUNE_ALIAS_LIST) {
  $paths = [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_PRUNE_ALIAS_LIST, [System.Text.Encoding]::UTF8)
  if ($paths.Length % 3 -ne 0) { throw 'Incomplete sync alias prune record' }
  for ($i = 0; $i -lt $paths.Length; $i += 3) {
    $old = [SandRunFileIdentity]::Read($ws, $paths[$i])
    if ($null -eq $old -or $old -ne [SandRunFileIdentity]::Read($ws, $paths[$i+1])) { continue }
    $dir = $paths[$i+2]
    if ($null -ne [SandRunFileIdentity]::Read($ws, $dir)) {
      [System.IO.Directory]::Delete((Join-Path $ws $dir))
    }
  }
}
if ($env:SANDRUN_SYNC_ARCHIVE) {
  & "$env:SystemRoot\System32\tar.exe" -x -m -f $env:SANDRUN_SYNC_ARCHIVE -C $ws
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
if ($env:SANDRUN_SYNC_NEW_ARCHIVE) {
  $stage = $env:SANDRUN_SYNC_STAGE
  [IO.Directory]::CreateDirectory($stage) | Out-Null
  if (!(Test-CreatedFilesDir $created)) {
    $attributes = [SandRunFileIdentity]::Attributes($created)
    $directory = [IO.FileAttributes]::Directory
    if ($null -eq $attributes) {
      [IO.Directory]::CreateDirectory($created) | Out-Null
    } elseif (($attributes -band ($directory -bor [IO.FileAttributes]::ReparsePoint)) -ne $directory -or
        [IO.Directory]::GetFileSystemEntries($created).Length -ne 0) {
      throw 'Sync evidence path already exists'
    }
    [IO.File]::Open((Join-Path $created '.sandrun-owned'), [IO.FileMode]::CreateNew).Dispose()
  }
  & "$env:SystemRoot\System32\tar.exe" -x -m -f $env:SANDRUN_SYNC_NEW_ARCHIVE -C $stage
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

  $paths = Read-SyncFilePairs $env:SANDRUN_SYNC_NEW_FILES
  for ($i = 0; $i -lt $paths.Length; $i += 2) {
    $p = $paths[$i]
    if (![SandRunFileIdentity]::SafeParents($ws, $p, $true)) {
      throw ('Cannot install sync file through non-directory or reparse point: ' + $p)
    }
    $target = Join-Path $ws $p
    $witness = Join-Path $created $paths[$i+1]
    $source = Join-Path $stage $p
    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($target)) | Out-Null
    if ([SandRunFileIdentity]::Owns($target, $witness)) { [IO.File]::Delete($target) }
    $attributes = [SandRunFileIdentity]::Attributes($target)
    if ($null -ne $attributes) {
      if ($attributes -band [IO.FileAttributes]::Directory) { [IO.Directory]::Delete($target) }
      [SandRunFileIdentity]::Replace($target, $source)
    } else {
      # The witness exists before the file can appear in the workspace.
      [IO.File]::Delete($witness)
      [SandRunFileIdentity]::Link($witness, $source)
      [SandRunFileIdentity]::Link($target, $source)
    }
  }
}
if ($env:SANDRUN_SYNC_LINK_LIST) {
  foreach ($line in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_LINK_LIST, [System.Text.Encoding]::UTF8)) {
    if ($line -eq '') { continue }
    $parts = $line.Split([char]9, 2)
    $t = Join-Path $ws $parts[0]
    try {
      [System.IO.Directory]::CreateDirectory((Split-Path -Parent $t)) | Out-Null
      if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Force }
      New-Item -ItemType SymbolicLink -Path $t -Value $parts[1] | Out-Null
    } catch {
      [Console]::Out.WriteLine('SANDRUN-LINK-FAILED ' + $parts[0])
    }
  }
}
exit 0`,
	opCleanup: `$ProgressPreference = 'SilentlyContinue'` + windowsCreatedFilesDir + `
$status = 0
foreach ($f in @($env:SANDRUN_SYNC_ARCHIVE, $env:SANDRUN_SYNC_NEW_ARCHIVE, $env:SANDRUN_SYNC_NEW_FILES, $env:SANDRUN_SYNC_RECOVER_FILES, $env:SANDRUN_SYNC_DELETE_LIST, $env:SANDRUN_SYNC_REPLACE_FILE_LIST, $env:SANDRUN_SYNC_REPLACE_ALIAS_LIST, $env:SANDRUN_SYNC_PRUNE_LIST, $env:SANDRUN_SYNC_PRUNE_ALIAS_LIST, $env:SANDRUN_SYNC_LINK_LIST)) {
  try {
    if ($f -and (Test-Path -LiteralPath $f -ErrorAction Stop)) {
      Remove-Item -LiteralPath $f -Force -ErrorAction Stop
    }
  } catch {
    $status = 1
    Write-Error -ErrorRecord $_ -ErrorAction Continue
  }
}
foreach ($dir in @($env:SANDRUN_SYNC_STAGE, $env:SANDRUN_SYNC_CREATED_FILES)) {
  if ($dir -eq $env:SANDRUN_SYNC_CREATED_FILES -and !(Test-CreatedFilesDir $dir)) { continue }
  try {
    if ($dir -and (Test-Path -LiteralPath $dir -ErrorAction Stop)) {
      $item = Get-Item -LiteralPath $dir -Force -ErrorAction Stop
      if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        [IO.Directory]::Delete($dir)
      } else {
        Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction Stop
      }
    }
  } catch {
    if ($dir -eq $env:SANDRUN_SYNC_CREATED_FILES) { $status = $status -bor 2 }
    else { $status = $status -bor 1 }
    Write-Error -ErrorRecord $_ -ErrorAction Continue
  }
}
try {
  if ($env:SANDRUN_SYNC_PENDING_UPDATES -and ($status -band 2) -eq 0) {
    [System.IO.File]::Delete($env:SANDRUN_SYNC_PENDING_UPDATES)
  }
} catch {
  $status = $status -bor 2
  Write-Error -ErrorRecord $_ -ErrorAction Continue
}
$l = $env:SANDRUN_SYNC_LOCK
try {
  if ($l -and (Test-Path -LiteralPath $l -ErrorAction Stop)) {
    Remove-Item -LiteralPath $l -Recurse -Force -ErrorAction Stop
  }
} catch {
  $status = $status -bor 1
  Write-Error -ErrorRecord $_ -ErrorAction Continue
}
exit $status`,
	opProbe: `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$p = $env:SANDRUN_DOWNLOAD_PATH
if (Test-Path -LiteralPath $p -PathType Container) {
  & "$env:SystemRoot\System32\tar.exe" -c -f $env:SANDRUN_DOWNLOAD_ARCHIVE -C $p .
  if ($LASTEXITCODE -ne 0) { exit 1 }
  [Console]::Out.WriteLine('dir ' + (Get-Item -LiteralPath $env:SANDRUN_DOWNLOAD_ARCHIVE).Length)
} elseif (Test-Path -LiteralPath $p -PathType Leaf) {
  [Console]::Out.WriteLine('file ' + (Get-Item -LiteralPath $p).Length)
} else {
  exit 66
}`,
	opRemoveArchive: `$ProgressPreference = 'SilentlyContinue'
$f = $env:SANDRUN_DOWNLOAD_ARCHIVE
try {
  if ($f -and (Test-Path -LiteralPath $f -ErrorAction Stop)) {
    Remove-Item -LiteralPath $f -Force -ErrorAction Stop
  }
} catch {
  Write-Error -ErrorRecord $_ -ErrorAction Continue
  exit 1
}
exit 0`,
}

// guestOp names one guest command.
type guestOp int

const (
	opLock guestOp = iota + 1
	opApply
	opCleanup
	opProbe
	opRemoveArchive
)

func (op guestOp) String() string {
	switch op {
	case opLock:
		return "lock"
	case opApply:
		return "apply"
	case opCleanup:
		return "cleanup"
	case opProbe:
		return "probe"
	case opRemoveArchive:
		return "remove-archive"
	}
	return fmt.Sprintf("guestOp(%d)", int(op))
}

// guestCommand returns the argument array of a guest command for os.
func guestCommand(os sandrunv1.GuestOs, op guestOp) ([]string, error) {
	switch os {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
		return []string{"sh", "-c", posixScripts[op], "sandrun"}, nil
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		return []string{
			"powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive",
			"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(windowsScripts[op]),
		}, nil
	}
	return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: unsupported guest OS %s", os))
}

// encodePowerShell returns the -EncodedCommand form of script: base64 of
// its UTF-16LE encoding.
func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 0, len(u)*2)
	for _, r := range u {
		b = append(b, byte(r), byte(r>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}

// guestResult is the captured result of a guest command.
type guestResult struct {
	exitCode int64
	// stdout holds the initial chunks through the one that reaches guestOutputLimit.
	stdout []byte
	// stderr holds up to the last guestOutputLimit bytes.
	stderr []byte
	// linkFailures lists the paths of all linkFailedPrefix lines of
	// stdout, also those after the captured start of stdout.
	linkFailures []string
	// outputLost is true when linkFailures can be incomplete: the exec
	// lost output, or a stdout line was longer than guestOutputLimit.
	outputLost bool
}

// guestOutputLimit sets the stdout capture threshold, the stderr capture
// limit and the maximum line length for the link failure scan.
const guestOutputLimit = 64 << 10

// appendGuestStderr keeps the latest guestOutputLimit bytes in stream order.
func appendGuestStderr(tail, chunk []byte) []byte {
	if len(chunk) >= guestOutputLimit {
		return append(tail[:0], chunk[len(chunk)-guestOutputLimit:]...)
	}
	if overflow := len(tail) + len(chunk) - guestOutputLimit; overflow > 0 {
		copy(tail, tail[overflow:])
		tail = tail[:len(tail)-overflow]
	}
	return append(tail, chunk...)
}

// linkFailureScan finds the linkFailedPrefix lines in a stdout stream
// that arrives in chunks.
type linkFailureScan struct {
	line  []byte
	long  bool // the current line is longer than guestOutputLimit
	lost  bool
	paths []string
}

func (s *linkFailureScan) write(b []byte) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		part := b
		if i >= 0 {
			part = b[:i]
		}
		if !s.long {
			if len(s.line)+len(part) > guestOutputLimit {
				s.long, s.lost, s.line = true, true, s.line[:0]
			} else {
				s.line = append(s.line, part...)
			}
		}
		if i < 0 {
			return
		}
		s.end()
		b = b[i+1:]
	}
}

// end ends the current line.
func (s *linkFailureScan) end() {
	if !s.long {
		line := strings.TrimRight(string(s.line), "\r")
		if rel, ok := strings.CutPrefix(line, linkFailedPrefix); ok {
			s.paths = append(s.paths, rel)
		}
	}
	s.line, s.long = s.line[:0], false
}

// guestRoot returns a working directory that is independent of the workspace.
func guestRoot(s *sandrunv1.DevSession) string {
	switch s.GetGuestOs() {
	case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
		return "/"
	case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
		p := s.GetWorkspacePath()
		if len(p) >= 3 && isASCIILetter(p[0]) && p[1:3] == `:\` {
			return p[:3]
		}
	}
	return ""
}

// runGuest runs one guest command through Exec and captures its output.
// It returns a result only when the command reports an explicit exit code.
func (c *Client) runGuest(ctx context.Context, s *sandrunv1.DevSession, op guestOp, env map[string]string) (*guestResult, error) {
	cmd, err := guestCommand(s.GetGuestOs(), op)
	if err != nil {
		return nil, err
	}
	if s.GetGuestOs() == sandrunv1.GuestOs_GUEST_OS_MACOS {
		// Keep macOS tar from adding AppleDouble (._) files.
		env["COPYFILE_DISABLE"] = "1"
	}
	var out bytes.Buffer
	var stderr []byte
	var scan linkFailureScan
	res, err := c.Exec(ctx, ExecParams{
		OrganizationID:   s.GetOrganizationId(),
		DevSessionID:     s.GetDevSessionId(),
		Command:          cmd,
		WorkingDirectory: guestRoot(s),
		Env:              env,
		OnEvent: func(ev ExecEvent) error {
			switch ev.Kind {
			case ExecEventStdout:
				if out.Len() < guestOutputLimit {
					out.Write(ev.Data)
				}
				scan.write(ev.Data)
			case ExecEventStderr:
				stderr = appendGuestStderr(stderr, ev.Data)
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	c.logger.DebugContext(ctx, "SandRun guest command ended", "op", op.String(), "exec_id", res.ExecID, "result", res.Kind.String())
	switch res.Kind {
	case ExecResultFailed:
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the guest %s command could not start (%s): %s", op, enumText(res.FailureReason), res.FailureMessage))
	case ExecResultSandboxEnded:
		return nil, localError(connect.CodeFailedPrecondition, fmt.Errorf("sandrun: the dev session ended during the guest %s command (%s)", op, res.SandboxEndReason))
	}
	if res.Signal != nil {
		return nil, localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command ended with signal %d", op, *res.Signal))
	}
	if res.ExitCode == nil {
		return nil, localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited without an exit status", op))
	}
	scan.end()
	return &guestResult{
		exitCode:     *res.ExitCode,
		stdout:       out.Bytes(),
		stderr:       stderr,
		linkFailures: scan.paths,
		outputLost:   scan.lost || res.Incomplete,
	}, nil
}

func (c *Client) recoverGuestExec(ctx context.Context, s *sandrunv1.DevSession, streamErr *ExecStreamError) (*ExecResult, error) {
	waitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), guestExecRecoveryWait)
	defer cancel()
	return c.AttachExec(waitCtx, AttachParams{
		OrganizationID: s.GetOrganizationId(),
		DevSessionID:   s.GetDevSessionId(),
		ExecID:         streamErr.ExecID,
		StdoutOffset:   streamErr.StdoutOffset,
		StderrOffset:   streamErr.StderrOffset,
	})
}

// failure returns the error of a guest command that exited with a nonzero
// code. The message carries the end of its standard error, which describes
// guest paths only, never file contents.
func (r *guestResult) failure(op guestOp) error {
	const excerptLimit = 2000
	stderr := r.stderr
	if len(stderr) == guestOutputLimit {
		// A full raw tail can start inside a UTF-8 character.
		for len(stderr) > 0 && !utf8.RuneStart(stderr[0]) {
			stderr = stderr[1:]
		}
	}
	truncated := len(stderr) < len(r.stderr)
	msg := strings.TrimSpace(string(stderr))
	if len(msg) > excerptLimit {
		msg = msg[len(msg)-excerptLimit:]
		for len(msg) > 0 && !utf8.RuneStart(msg[0]) {
			msg = msg[1:]
		}
		truncated = true
	}
	if msg == "" {
		return localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited with code %d", op, r.exitCode))
	}
	if truncated {
		msg = "..." + msg
	}
	return localError(connect.CodeInternal, fmt.Errorf("sandrun: the guest %s command exited with code %d: %s", op, r.exitCode, msg))
}

func enumText(e interface{ String() string }) string { return strings.ToLower(e.String()) }

// Guest paths.

// guestSep returns the path separator of os.
func guestSep(os sandrunv1.GuestOs) string {
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		return `\`
	}
	return "/"
}

// guestIsAbs reports whether p is an absolute path of os.
func guestIsAbs(os sandrunv1.GuestOs, p string) bool {
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		driveRooted := len(p) >= 3 && isASCIILetter(p[0]) && p[1] == ':' && isWindowsPathSeparator(p[2])
		unc := len(p) >= 2 && isWindowsPathSeparator(p[0]) && isWindowsPathSeparator(p[1])
		return driveRooted || unc
	}
	return strings.HasPrefix(p, "/")
}

func isWindowsPathSeparator(b byte) bool { return b == '\\' || b == '/' }

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// guestTrim removes trailing separators of p, but keeps a root.
func guestTrim(os sandrunv1.GuestOs, p string) string {
	cut := "/"
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		cut = `\/`
	}
	t := strings.TrimRight(p, cut)
	if t == "" || (os == sandrunv1.GuestOs_GUEST_OS_WINDOWS && len(t) == 2 && t[1] == ':') {
		return p
	}
	return t
}

// guestJoin joins the workspace path and a slash-separated relative path.
func guestJoin(os sandrunv1.GuestOs, base, rel string) string {
	base = guestTrim(os, base)
	rel = strings.TrimLeft(rel, "/")
	if os == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		rel = strings.ReplaceAll(rel, "/", `\`)
	}
	if rel == "" || rel == "." {
		return base
	}
	if strings.HasSuffix(base, guestSep(os)) {
		return base + rel
	}
	return base + guestSep(os) + rel
}

// guestResolve returns p as an absolute guest path: p itself when it is
// absolute, otherwise p relative to the workspace path.
func guestResolve(s *sandrunv1.DevSession, p string) string {
	if guestIsAbs(s.GetGuestOs(), p) {
		return p
	}
	return guestJoin(s.GetGuestOs(), s.GetWorkspacePath(), p)
}

// guestSibling returns the path next to the workspace: the workspace path
// without trailing separators followed by suffix.
func guestSibling(s *sandrunv1.DevSession, suffix string) string {
	return guestTrim(s.GetGuestOs(), s.GetWorkspacePath()) + suffix
}

// errNoWorkspace reports a dev session without a workspace path.
var errNoWorkspace = errors.New("sandrun: the dev session has no workspace path")
