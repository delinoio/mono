// SPDX-License-Identifier: Apache-2.0

package sandrun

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
	guestEnvDeletes        = "SANDRUN_SYNC_DELETE_LIST"
	guestEnvReplaceFiles   = "SANDRUN_SYNC_REPLACE_FILE_LIST"
	guestEnvAliasReplace   = "SANDRUN_SYNC_REPLACE_ALIAS_LIST"
	guestEnvPrunes         = "SANDRUN_SYNC_PRUNE_LIST"
	guestEnvAliasPrunes    = "SANDRUN_SYNC_PRUNE_ALIAS_LIST"
	guestEnvLinks          = "SANDRUN_SYNC_LINK_LIST"
	// The inspect command takes the workspace in its own variable so that only
	// the apply command carries guestEnvWorkspace.
	guestEnvInspectWorkspace = "SANDRUN_SYNC_INSPECT_WORKSPACE"
	guestEnvInspectList      = "SANDRUN_SYNC_INSPECT_LIST"
	guestEnvInspectResult    = "SANDRUN_SYNC_INSPECT_RESULT"
	guestEnvCreatedRecord    = "SANDRUN_SYNC_CREATED_RECORD"
	guestEnvPath             = "SANDRUN_DOWNLOAD_PATH"
	guestEnvDLArchive        = "SANDRUN_DOWNLOAD_ARCHIVE"
)

// exitLocked is the exit code of the lock command when the lock exists.
const exitLocked = 75

// exitWorkspaceMissing means the lock was acquired but the workspace is missing.
const exitWorkspaceMissing = 76

// exitPendingCleanupFailed is the sync cleanup exit status bit for a
// failure to remove the pending update list or the created-file record.
// Bit 1 covers other cleanup.
const exitPendingCleanupFailed = 2

// exitNotFound is the exit code of the download probe for a missing path.
const exitNotFound = 66

// exitUnsupportedType is the exit code of the POSIX download probe for an
// existing path that is neither a directory nor a regular file, for example a
// FIFO, a socket or a device. It keeps exitNotFound reserved for a missing
// path.
const exitUnsupportedType = 67

// linkFailedPrefix starts each stdout line of the Windows apply command for
// a symbolic link that the guest could not create.
const linkFailedPrefix = "SANDRUN-LINK-FAILED "

// pruneDoneLine is the stdout line that the apply command writes after it
// ran both directory prune steps without failing. Without it, a nonzero exit
// status leaves open whether the prune or a later step (extraction, link
// creation) failed, and the SDK assumes the prune did.
const pruneDoneLine = "SANDRUN-PRUNE-DONE"

// deleteSkippedPrefix starts each stdout line of the apply command for a path
// that it did not remove because a parent of the path is a symbolic link or,
// on Windows, another reparse point such as a junction. The line holds the
// slash-separated path in hexadecimal, because a POSIX guest path can hold a
// line break.
const deleteSkippedPrefix = "SANDRUN-DELETE-SKIPPED "

// downloadArchiveExclude is the tar exclusion pattern of the probe command.
// It matches the name of the temporary guest archive of a download,
// `<workspace name>.sandrun-download-<uuid>.tar`, at any depth, so that a
// download of the workspace parent or a higher directory does not pack the
// archive of a download that still reads it. The pattern spells out the
// shape of a UUID, so that an ordinary file does not match it. It uses only
// the `*` and `?` wildcards that GNU tar and bsdtar (macOS and the tar.exe of
// Windows) share. It does not contain a quote, so that the POSIX and
// PowerShell scripts embed it in single quotes. Keep it in line with the
// name that download.go gives the archive.
const downloadArchiveExclude = "*.sandrun-download-????????-????-????-????-????????????.tar"

// posixLinked is the sh function linked of the POSIX scripts. It succeeds when
// a parent of a workspace-relative path is a symbolic link, so that the path
// can name an entry outside the workspace. Its variable must not be a name
// that a caller uses, because sh functions have no local variables.
const posixLinked = `
  linked() {
    ancestor=$1
    while :; do
      case $ancestor in
        */*) ancestor=${ancestor%/*}; if [ -L "$ancestor" ]; then return 0; fi ;;
        *) return 1 ;;
      esac
    done
  }`

// posixDenied is the sh function denied of the POSIX scripts. The test builtin
// fails in the same way for a missing path and for a lookup that the guest user
// may not make, for example below a directory without search permission, so
// denied asks ls for the reason. It succeeds only for a denied lookup and then
// leaves the ls message in lookup. LC_ALL=C keeps the reason in English. It
// follows symbolic links, like test -e.
//
// The trailing slash works around the ls of macOS: its fts library lists a
// symbolic link that it cannot follow as the link itself, without an error. The
// slash makes the kernel follow the link also in that fallback, so a denied
// target is reported. A reachable non-directory then fails with "Not a
// directory", which is not a denial. Remove the slash when ls -dL on every
// supported guest reports a link that it cannot follow because of a denial.
const posixDenied = `
  denied() {
    lookup=$(LC_ALL=C ls -dL -- "$1/" 2>&1 >/dev/null)
    case $lookup in
      *": Permission denied") return 0 ;;
    esac
    return 1
  }`

// posixSkip is the sh function skip of the apply command. It reports a path
// that stays in the guest with a deleteSkippedPrefix line. A path that does
// not exist needs no report.
const posixSkip = `
  skip() {
    if [ -e "$1" ] || [ -L "$1" ]; then
      hex=$(printf %s "$1" | od -A n -v -t x1) || return 1
      printf "` + deleteSkippedPrefix + `"
      printf %s $hex
      printf "\n"
    fi
  }`

// posixScripts are the sh scripts of Linux and macOS guests.
var posixScripts = map[guestOp]string{
	opLock: `if [ "$SANDRUN_SYNC_FORCE" = 1 ]; then rm -rf "$SANDRUN_SYNC_LOCK" || exit 1; fi
if mkdir "$SANDRUN_SYNC_LOCK"; then
  if [ -d "$SANDRUN_SYNC_WORKSPACE" ]; then exit 0; fi
  exit 76
fi
if [ -e "$SANDRUN_SYNC_LOCK" ] || [ -L "$SANDRUN_SYNC_LOCK" ]; then exit 75; fi
exit 1`,
	opApply: `set -e
if [ -n "$SANDRUN_SYNC_STALE_MANIFEST" ]; then rm -f "$SANDRUN_SYNC_STALE_MANIFEST"; fi
mkdir -p "$SANDRUN_SYNC_WORKSPACE"
cd "$SANDRUN_SYNC_WORKSPACE"
# No step below removes a path that has a symbolic link among its parents.
if [ -n "$SANDRUN_SYNC_DELETE_LIST" ]; then
  xargs -0 sh -c '` + posixLinked + posixSkip + `
    for p do
      if linked "$p"; then
        status=0
        for q do
          if linked "$q"; then skip "$q" || status=1; else rm -f -- "$q" || status=1; fi
        done
        exit "$status"
      fi
    done
    exec rm -f -- "$@"' sandrun < "$SANDRUN_SYNC_DELETE_LIST"
fi
if [ -n "$SANDRUN_SYNC_REPLACE_ALIAS_LIST" ]; then
  # Apple xargs with -0 and -x splits records even with -n 2.
  xargs -0 -n 2 sh -c '` + posixLinked + posixSkip + `
    [ "$#" -eq 2 ] || exit 255
    old=$1 incoming=$2
    if [ ! -L "$old" ] && [ ! -L "$incoming" ] && [ -d "$old" ] && [ "$old" -ef "$incoming" ]; then
      exit 0
    fi
    if linked "$old"; then skip "$old"; exit; fi
    rm -f -- "$old"' sandrun < "$SANDRUN_SYNC_REPLACE_ALIAS_LIST"
fi
if [ -n "$SANDRUN_SYNC_REPLACE_FILE_LIST" ]; then
  xargs -0 sh -c '` + posixLinked + posixSkip + `
  for p do
    if [ ! -L "$p" ] && [ -d "$p" ]; then continue; fi
    if linked "$p"; then skip "$p" || exit 1; continue; fi
    rm -f -- "$p" || exit 1
  done' sandrun < "$SANDRUN_SYNC_REPLACE_FILE_LIST"
fi
if [ -n "$SANDRUN_SYNC_PRUNE_LIST" ]; then
  xargs -0 sh -c '` + posixLinked + `
  for d do
    if [ -d "$d" ] && [ ! -L "$d" ] && ! linked "$d"; then rmdir -- "$d" || exit 1; fi
  done' sandrun < "$SANDRUN_SYNC_PRUNE_LIST"
fi
if [ -n "$SANDRUN_SYNC_PRUNE_ALIAS_LIST" ]; then
  # With -0 and -x, Apple xargs passes one path per invocation even with -n 3.
  xargs -0 -n 3 sh -c '` + posixLinked + `
    [ "$#" -eq 3 ] || exit 255
    old=$1 incoming=$2 d=$3
    if [ ! -L "$old" ] && [ ! -L "$incoming" ] && [ -d "$old" ] && [ "$old" -ef "$incoming" ]; then
      if [ -d "$d" ] && [ ! -L "$d" ] && ! linked "$d"; then rmdir -- "$d" || exit 255; fi
    fi' sandrun < "$SANDRUN_SYNC_PRUNE_ALIAS_LIST"
fi
# Tell the host that the prune steps passed, so that a later failure is not
# reported as retained guest data.
echo SANDRUN-PRUNE-DONE
if [ -n "$SANDRUN_SYNC_ARCHIVE" ]; then
  # GNU tar otherwise applies archive parent metadata to existing directories.
  tar_version=$(LC_ALL=C tar --version 2>/dev/null) || tar_version=
  case "$tar_version" in
    "tar (GNU tar) "*) tar --no-overwrite-dir -x -m -o -f "$SANDRUN_SYNC_ARCHIVE" ;;
    *) tar -x -m -o -f "$SANDRUN_SYNC_ARCHIVE" ;;
  esac
fi`,
	// The inspect command reports one line per list entry, in list order. Each
	// entry is a mode character (h: hash a regular file, e: check existence)
	// followed by a workspace-relative path. The line is "absent" when the path
	// does not exist, "file" or "file <sha256>" for a regular file, "unverified"
	// when the hash cannot be computed or when the path or one of its parents
	// cannot be inspected, and "other" for a symbolic link, a directory, any
	// other entry, or a path below a symbolic link. On Linux and macOS, only
	// mode h reports a denied lookup as "unverified"; mode e reports it as
	// "absent".
	opInspect: `set -e
cd "$SANDRUN_SYNC_INSPECT_WORKSPACE"
: > "$SANDRUN_SYNC_INSPECT_RESULT"
xargs -0 sh -c '` + posixLinked + posixDenied + `
  sha() {
    if command -v sha256sum >/dev/null 2>&1; then h=$(sha256sum < "$1") || return 1
    elif command -v shasum >/dev/null 2>&1; then h=$(shasum -a 256 < "$1") || return 1
    else return 1
    fi
    printf "%s" "${h%% *}"
  }
  for t do
    mode=${t%"${t#?}"}
    p=${t#?}
    state=
    if linked "$p"; then state=other; fi
    if [ -z "$state" ]; then
      if [ -L "$p" ]; then state=other
      elif [ ! -e "$p" ]; then
        if [ "$mode" = h ] && denied "$p"; then state=unverified; else state=absent; fi
      elif [ ! -f "$p" ]; then state=other
      elif [ "$mode" = h ]; then
        if h=$(sha "$p"); then state="file $h"; else state=unverified; fi
      else state=file
      fi
    fi
    printf "%s\n" "$state" >> "$SANDRUN_SYNC_INSPECT_RESULT"
  done' sandrun < "$SANDRUN_SYNC_INSPECT_LIST"`,
	opCleanup: `status=0
for f in "$SANDRUN_SYNC_ARCHIVE" "$SANDRUN_SYNC_DELETE_LIST" "$SANDRUN_SYNC_REPLACE_FILE_LIST" "$SANDRUN_SYNC_REPLACE_ALIAS_LIST" "$SANDRUN_SYNC_PRUNE_LIST" "$SANDRUN_SYNC_PRUNE_ALIAS_LIST" "$SANDRUN_SYNC_INSPECT_LIST" "$SANDRUN_SYNC_INSPECT_RESULT"; do
  if [ -n "$f" ]; then rm -f "$f" || status=1; fi
done
if [ -n "$SANDRUN_SYNC_PENDING_UPDATES" ]; then rm -f "$SANDRUN_SYNC_PENDING_UPDATES" || status=$((status | 2)); fi
if [ -n "$SANDRUN_SYNC_CREATED_RECORD" ]; then rm -f "$SANDRUN_SYNC_CREATED_RECORD" || status=$((status | 2)); fi
if [ -n "$SANDRUN_SYNC_LOCK" ]; then rm -rf "$SANDRUN_SYNC_LOCK" || status=$((status | 1)); fi
exit "$status"`,
	// A denied lookup is not a missing path: the probe exits with code 1 and
	// writes the ls message to standard error.
	opProbe: `p="$SANDRUN_DOWNLOAD_PATH"` + posixDenied + `
if [ -d "$p" ]; then
  tar -c -f "$SANDRUN_DOWNLOAD_ARCHIVE" --exclude '` + downloadArchiveExclude + `' -C "$p" . || exit 1
  kind=dir
  p="$SANDRUN_DOWNLOAD_ARCHIVE"
elif [ -f "$p" ]; then
  kind=file
elif [ -e "$p" ]; then
  exit 67
elif denied "$p"; then
  printf '%s\n' "$lookup" >&2
  exit 1
else
  exit 66
fi
size=$(wc -c < "$p") || exit 1
printf '%s %s\n' "$kind" "$size"`,
	opRemoveArchive: `rm -f "$SANDRUN_DOWNLOAD_ARCHIVE"`,
}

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
$ws = $env:SANDRUN_SYNC_WORKSPACE
if ($env:SANDRUN_SYNC_STALE_MANIFEST) { [System.IO.File]::Delete($env:SANDRUN_SYNC_STALE_MANIFEST) }
[System.IO.Directory]::CreateDirectory($ws) | Out-Null
# Writes UTF-8 bytes without a BOM to the raw stdout stream. Console.Out
# encodes with the console code page, which can turn a non-ASCII path into
# replacement characters that the host cannot match.
function Write-Line($line) {
  $b = (New-Object System.Text.UTF8Encoding($false)).GetBytes($line + [char]10)
  $o = [Console]::OpenStandardOutput()
  $o.Write($b, 0, $b.Length)
  $o.Flush()
}
# Returns the attributes of the entry itself, or $null when it does not exist.
# A path of 260 or more characters needs the \\?\ form, as in inspect.
function Get-Attributes($path) {
  if ($path.Length -ge 260 -and $path -match '^[A-Za-z]:') { $path = '\\?\' + $path.Replace('/', '\') }
  try { return [System.IO.File]::GetAttributes($path) }
  catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] { return $null }
}
# Reports whether a parent of $p below the workspace is a reparse point, so
# that $p can name an entry outside the workspace.
function Test-Linked($p) {
  $parts = $p.Split('\')
  $cur = $ws
  for ($i = 0; $i -lt $parts.Length - 1; $i++) {
    $cur = Join-Path $cur $parts[$i]
    if ((Get-Attributes $cur) -band [System.IO.FileAttributes]::ReparsePoint) { return $true }
  }
  return $false
}
# Test-Linked for a removal. Reports an existing path that the link keeps.
# Without $all, a real directory is not reported: its step never removes it.
function Test-Kept($p, $all) {
  if (-not (Test-Linked $p)) { return $false }
  $a = Get-Attributes (Join-Path $ws $p)
  # 0x410 is ReparsePoint and Directory.
  if ($null -ne $a -and ($all -or ($a -band 0x410) -ne 0x10)) {
    $hex = [System.BitConverter]::ToString([System.Text.Encoding]::UTF8.GetBytes($p.Replace('\', '/')))
    Write-Line ('SANDRUN-DELETE-SKIPPED ' + $hex.Replace('-', ''))
  }
  return $true
}
if ($env:SANDRUN_SYNC_DELETE_LIST) {
  foreach ($p in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_DELETE_LIST, [System.Text.Encoding]::UTF8)) {
    if ($p -eq '' -or (Test-Kept $p $true)) { continue }
    $t = Join-Path $ws $p
    if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Force }
  }
}
if ($env:SANDRUN_SYNC_REPLACE_ALIAS_LIST -or $env:SANDRUN_SYNC_PRUNE_ALIAS_LIST) {
  Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class SandRunDirectoryIdentity {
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

    private static bool IsRegularDirectory(FileAttributes attributes) {
        return (attributes & (FileAttributes.Directory | FileAttributes.ReparsePoint)) == FileAttributes.Directory;
    }

    public static string Read(string workspace, string relativePath) {
        string[] parts = relativePath.Split('\\');
        string path = workspace;
        // Check each parent before descending so identity lookup cannot traverse a junction.
        try {
            for (int i = 0; i < parts.Length - 1; i++) {
                path = Path.Combine(path, parts[i]);
                if (!IsRegularDirectory(File.GetAttributes(path))) return null;
            }
        } catch (FileNotFoundException) {
            return null;
        } catch (DirectoryNotFoundException) {
            return null;
        }

        path = Path.Combine(path, parts[parts.Length - 1]);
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
            if (!IsRegularDirectory(info.Attributes)) return null;
            return String.Format("{0}:{1}:{2}", info.VolumeSerial, info.IndexHigh, info.IndexLow);
        }
    }
}
'@
}
function Remove-ReplacedFile($p, $incoming) {
  if (Test-Kept $p $incoming) { return }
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
      $old = [SandRunDirectoryIdentity]::Read($ws, $p)
      if ($null -eq $old -or $old -ne [SandRunDirectoryIdentity]::Read($ws, $incoming)) {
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
    if ($p -eq '' -or (Test-Linked $p)) { continue }
    $t = Join-Path $ws $p
    if ((Test-Path -LiteralPath $t -PathType Container) -and -not ((Get-Attributes $t) -band [System.IO.FileAttributes]::ReparsePoint)) {
      [System.IO.Directory]::Delete($t)
    }
  }
}
if ($env:SANDRUN_SYNC_PRUNE_ALIAS_LIST) {
  $paths = [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_PRUNE_ALIAS_LIST, [System.Text.Encoding]::UTF8)
  if ($paths.Length % 3 -ne 0) { throw 'Incomplete sync alias prune record' }
  for ($i = 0; $i -lt $paths.Length; $i += 3) {
    $old = [SandRunDirectoryIdentity]::Read($ws, $paths[$i])
    if ($null -eq $old -or $old -ne [SandRunDirectoryIdentity]::Read($ws, $paths[$i+1])) { continue }
    $dir = $paths[$i+2]
    if ($null -ne [SandRunDirectoryIdentity]::Read($ws, $dir)) {
      [System.IO.Directory]::Delete((Join-Path $ws $dir))
    }
  }
}
# Tell the host that the prune steps passed, so that a later failure is not
# reported as retained guest data.
Write-Line 'SANDRUN-PRUNE-DONE'
if ($env:SANDRUN_SYNC_ARCHIVE) {
  & "$env:SystemRoot\System32\tar.exe" -x -m -f $env:SANDRUN_SYNC_ARCHIVE -C $ws
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
if ($env:SANDRUN_SYNC_LINK_LIST) {
  # New-Item -ItemType SymbolicLink needs a fully qualified target in Windows
  # PowerShell 5.1 and rejects a relative or dangling one. Call
  # CreateSymbolicLinkW directly so the target stays verbatim, relative to the
  # link's parent directory. Remove this when the guest minimum is PowerShell 7.
  Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.IO;
using System.Runtime.InteropServices;

public static class SandRunSymbolicLink {
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.U1)]
    private static extern bool CreateSymbolicLinkW(string link, string target, uint flags);

    private static string Resolve(string link, string target) {
        return Path.IsPathRooted(target) ? target : Path.Combine(Path.GetDirectoryName(link), target);
    }

    public static bool NamesDirectory(string link, string target) {
        return Directory.Exists(Resolve(link, target));
    }

    // Reports whether the target of link is path or a path below it.
    public static bool NamesPath(string link, string target, string path) {
        try {
            string named = Path.GetFullPath(Resolve(link, target)) + "\\";
            return named.StartsWith(Path.GetFullPath(path) + "\\", StringComparison.OrdinalIgnoreCase);
        } catch (ArgumentException) {
        } catch (NotSupportedException) {
        } catch (PathTooLongException) {
        }
        // A path that .NET cannot normalize, such as a failed link with a
        // colon in its name, names no link that Windows can create.
        return false;
    }

    // Returns true when it made a directory link.
    public static bool Create(string link, string target) {
        const uint directory = 0x1, allowUnprivilegedCreate = 0x2;
        uint flags = NamesDirectory(link, target) ? directory : 0;
        // Developer mode lets an unelevated process create links; hosts that
        // predate the flag reject it as an invalid parameter.
        if (CreateSymbolicLinkW(link, target, flags | allowUnprivilegedCreate)) return flags == directory;
        int error = Marshal.GetLastWin32Error();
        const int invalidParameter = 87;
        if (error == invalidParameter && CreateSymbolicLinkW(link, target, flags)) return flags == directory;
        throw new Win32Exception(error == invalidParameter ? Marshal.GetLastWin32Error() : error);
    }
}
'@
  $failed = New-Object System.Collections.Generic.List[string]
  function Write-LinkFailure($rel) {
    $failed.Add((Join-Path $ws $rel))
    Write-Line ('SANDRUN-LINK-FAILED ' + $rel)
  }
  $fileLinks = New-Object System.Collections.Generic.List[object]
  foreach ($line in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_LINK_LIST, [System.Text.Encoding]::UTF8)) {
    if ($line -eq '') { continue }
    $parts = $line.Split([char]9, 2)
    $t = Join-Path $ws $parts[0]
    try {
      [System.IO.Directory]::CreateDirectory((Split-Path -Parent $t)) | Out-Null
      if (Test-Path -LiteralPath $t) { Remove-Item -LiteralPath $t -Force }
      if (-not [SandRunSymbolicLink]::Create($t, $parts[1])) { $fileLinks.Add(@($parts[0], $t, $parts[1])) }
    } catch {
      Write-LinkFailure $parts[0]
    }
  }
  # A link gets the type that its target has when the link is created, so a
  # link that names a later link of the list can be a file link to a
  # directory. Recreate such links until a pass changes nothing. Also remove
  # and report a file link whose target is, or is below, a failed link,
  # because only a later sync can tell the type of that target.
  do {
    $changed = $false
    foreach ($l in $fileLinks.ToArray()) {
      $rel, $t, $target = $l
      try {
        $isDirectory = [SandRunSymbolicLink]::NamesDirectory($t, $target)
        $blocked = $false
        if (-not $isDirectory) {
          foreach ($f in $failed) {
            if ([SandRunSymbolicLink]::NamesPath($t, $target, $f)) { $blocked = $true; break }
          }
        }
        if (-not ($isDirectory -or $blocked)) { continue }
        [System.IO.File]::Delete($t)
        if ($isDirectory) { [SandRunSymbolicLink]::Create($t, $target) | Out-Null } else { Write-LinkFailure $rel }
      } catch {
        Write-LinkFailure $rel
      }
      $fileLinks.Remove($l) | Out-Null
      $changed = $true
    }
  } while ($changed)
}
exit 0`,
	// The inspect command follows the contract of the POSIX command. Its list
	// has one mode character and path per line, with backslash separators.
	opInspect: `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$ws = $env:SANDRUN_SYNC_INSPECT_WORKSPACE
$reparse = [System.IO.FileAttributes]::ReparsePoint
$directory = [System.IO.FileAttributes]::Directory
$lines = New-Object System.Collections.Generic.List[string]
# Windows PowerShell 5.1 cannot open a path of MAX_PATH (260) or more
# characters and can report an existing one as not found. The \\?\ form of a
# drive path has no such limit. Remove this when the guest minimum is a
# PowerShell that supports long paths.
function Get-LongPath($path) {
  return '\\?\' + $path.Replace([char]47, [char]92)
}
# Returns the attributes of the entry itself, without following a reparse
# point. Returns 'absent' only when Windows confirms that the entry does not
# exist, and 'unverified' for any other failure, such as a denied access, so
# that the sync keeps its recovery evidence. Get-Item with
# -ErrorAction SilentlyContinue cannot tell these cases apart.
function Get-EntryAttributes($path) {
  try {
    return [System.IO.File]::GetAttributes($path)
  } catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] {
    if ($path.Length -lt 260) { return 'absent' }
    # Ask again for a long path, because this result does not confirm absence.
    if ($path -notmatch '^[A-Za-z]:\\') { return 'unverified' }
    try {
      return [System.IO.File]::GetAttributes((Get-LongPath $path))
    } catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] {
      return 'absent'
    } catch {
      return 'unverified'
    }
  } catch {
    return 'unverified'
  }
}
foreach ($t in [System.IO.File]::ReadAllLines($env:SANDRUN_SYNC_INSPECT_LIST, [System.Text.Encoding]::UTF8)) {
  if ($t -eq '') { continue }
  $mode = $t.Substring(0, 1)
  $p = $t.Substring(1)
  $state = ''
  $parts = $p.Split([char]92)
  $cur = $ws
  for ($i = 0; $i -lt $parts.Length - 1; $i++) {
    $cur = Join-Path $cur $parts[$i]
    $attributes = Get-EntryAttributes $cur
    if ($attributes -is [string]) { $state = $attributes; break }
    if (($attributes -band $reparse) -or -not ($attributes -band $directory)) { $state = 'other'; break }
  }
  if ($state -eq '') {
    $full = Join-Path $ws $p
    $attributes = Get-EntryAttributes $full
    if ($attributes -is [string]) {
      $state = $attributes
    } elseif (($attributes -band $reparse) -or ($attributes -band $directory)) {
      $state = 'other'
    } elseif ($mode -eq 'h') {
      try {
        if ($full.Length -lt 260) {
          $hash = (Get-FileHash -LiteralPath $full -Algorithm SHA256).Hash
        } else {
          # Get-FileHash cannot open a long path.
          $stream = [System.IO.File]::OpenRead((Get-LongPath $full))
          try {
            $hash = [System.BitConverter]::ToString([System.Security.Cryptography.SHA256]::Create().ComputeHash($stream)).Replace('-', '')
          } finally {
            $stream.Dispose()
          }
        }
        $state = 'file ' + $hash.ToLowerInvariant()
      } catch {
        $state = 'unverified'
      }
    } else {
      $state = 'file'
    }
  }
  $lines.Add($state)
}
$text = ''
if ($lines.Count -gt 0) { $text = ($lines -join [string][char]10) + [char]10 }
[System.IO.File]::WriteAllText($env:SANDRUN_SYNC_INSPECT_RESULT, $text, (New-Object System.Text.UTF8Encoding($false)))
exit 0`,
	opCleanup: `$ProgressPreference = 'SilentlyContinue'
$status = 0
foreach ($f in @($env:SANDRUN_SYNC_ARCHIVE, $env:SANDRUN_SYNC_DELETE_LIST, $env:SANDRUN_SYNC_REPLACE_FILE_LIST, $env:SANDRUN_SYNC_REPLACE_ALIAS_LIST, $env:SANDRUN_SYNC_PRUNE_LIST, $env:SANDRUN_SYNC_PRUNE_ALIAS_LIST, $env:SANDRUN_SYNC_LINK_LIST, $env:SANDRUN_SYNC_INSPECT_LIST, $env:SANDRUN_SYNC_INSPECT_RESULT)) {
  try {
    if ($f -and (Test-Path -LiteralPath $f -ErrorAction Stop)) {
      Remove-Item -LiteralPath $f -Force -ErrorAction Stop
    }
  } catch {
    $status = 1
    Write-Error -ErrorRecord $_ -ErrorAction Continue
  }
}
foreach ($f in @($env:SANDRUN_SYNC_PENDING_UPDATES, $env:SANDRUN_SYNC_CREATED_RECORD)) {
  try {
    if ($f) {
      [System.IO.File]::Delete($f)
    }
  } catch [System.IO.DirectoryNotFoundException] {
    # File.Delete ignores a missing file but throws when the parent directory
    # is missing too. Both mean the file is already gone.
  } catch {
    $status = $status -bor 2
    Write-Error -ErrorRecord $_ -ErrorAction Continue
  }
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
# Windows PowerShell 5.1 cannot open a path of MAX_PATH (260) or more
# characters and can report an existing one as not found. .NET opens the \\?\
# form of such a path, which Windows takes literally, so this function also
# removes the . and .. segments that Windows would resolve. $keep counts the
# leading segments (a drive, or UNC, the server and the share) that ..
# cannot remove. A path that already has a device prefix stays as it is.
# Remove this when the guest minimum is a PowerShell that supports long paths.
function Get-LongPath($path) {
  $path = $path.Replace([char]47, [char]92)
  if ($path -match '^\\[\\?][?.]\\') { return '\\?\' + $path.Substring(4) }
  $keep = 1
  if ($path.StartsWith('\\')) { $path = 'UNC' + $path.Substring(1); $keep = 3 }
  $parts = New-Object System.Collections.Generic.List[string]
  foreach ($s in $path.Split([char[]]@([char]92), [System.StringSplitOptions]::RemoveEmptyEntries)) {
    if ($s -eq '..') {
      if ($parts.Count -gt $keep) { $parts.RemoveAt($parts.Count - 1) }
    } elseif ($s -ne '.') {
      $parts.Add($s)
    }
  }
  return '\\?\' + ($parts -join '\')
}
if ($p.Length -lt 260) {
  if (Test-Path -LiteralPath $p -PathType Container) {
    $directory = $true
  } elseif (Test-Path -LiteralPath $p -PathType Leaf) {
    # -Force lets Get-Item see a file with the Hidden or System attribute,
    # which it otherwise reports as not found.
    [Console]::Out.WriteLine('file ' + (Get-Item -LiteralPath $p -Force).Length)
    exit 0
  } else {
    exit 66
  }
} else {
  $long = Get-LongPath $p
  # No Windows name holds a wildcard, but GetAttributes can accept one.
  if ($long.Substring(4).IndexOfAny([char[]]'*?') -ge 0) { exit 66 }
  # Only these two failures confirm that the path does not exist.
  try {
    $attributes = [System.IO.File]::GetAttributes($long)
  } catch [System.IO.FileNotFoundException], [System.IO.DirectoryNotFoundException] {
    exit 66
  }
  $directory = [bool]($attributes -band [System.IO.FileAttributes]::Directory)
  if (-not $directory) {
    if ($p -match '[\\/]$') { exit 66 }
    [Console]::Out.WriteLine('file ' + (New-Object System.IO.FileInfo($long)).Length)
    exit 0
  }
}
$source = $p
$junction = $null
# The tar.exe of Windows cannot change to a directory of 259 or more
# characters, not even in the \\?\ form, so pack it through a short temporary
# junction. New-Item makes an unusable junction for a \\?\ target, so use
# mklink, which reads both paths from the environment. A junction cannot name a
# network volume, so such a UNC directory fails here. Remove this when the
# guest tar.exe supports long paths.
if ($p.Length -ge 259) {
  $junction = [System.IO.Path]::GetTempPath() + 'sandrun-download-' + [guid]::NewGuid()
  $env:SANDRUN_DOWNLOAD_JUNCTION = $junction
  $env:SANDRUN_DOWNLOAD_TARGET = Get-LongPath $p
  & cmd.exe /d /v:off /c 'mklink /J "%SANDRUN_DOWNLOAD_JUNCTION%" "%SANDRUN_DOWNLOAD_TARGET%" >nul'
  if ($LASTEXITCODE -ne 0) { exit 1 }
  $source = $junction
}
try {
  & "$env:SystemRoot\System32\tar.exe" -c -f $env:SANDRUN_DOWNLOAD_ARCHIVE --exclude '` + downloadArchiveExclude + `' -C $source .
  $status = $LASTEXITCODE
} finally {
  # Without recursion this removes only the junction, never its target.
  if ($junction) { [System.IO.Directory]::Delete($junction) }
}
if ($status -ne 0) { exit 1 }
[Console]::Out.WriteLine('dir ' + (Get-Item -LiteralPath $env:SANDRUN_DOWNLOAD_ARCHIVE -Force).Length)`,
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
