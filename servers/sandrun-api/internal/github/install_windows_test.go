// SPDX-License-Identifier: FSL-1.1-ALv2

package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestInstallAndStartCommandsWindowsACL uses Windows PowerShell with simulated
// ACL operations and, when elevated, with a disposable NTFS runner directory.
func TestInstallAndStartCommandsWindowsACL(t *testing.T) {
	t.Parallel()
	const policy = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	const extraGrant = policy + "(A;OICI;FA;;;WD)"
	for _, tc := range []struct {
		name    string
		initial string
		failAt  string
		dirPath string
		wantOps string
		wantErr string
	}{
		{name: "cached", initial: policy, wantOps: "read"},
		{name: "launcher-directory", initial: policy, dirPath: "run.cmd", wantOps: "download", wantErr: "injected download failure"},
		{name: "listener-directory", initial: policy, dirPath: `bin\Runner.Listener.exe`, wantOps: "download", wantErr: "injected download failure"},
		{name: "cached-reordered", initial: "O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)", wantOps: "read"},
		{name: "retry-extra-grant", initial: extraGrant, wantOps: "read,write,read"},
		{name: "retry-wrong-owner", initial: "O:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "retry-unprotected", initial: "O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "retry-wrong-rights", initial: "O:BAD:P(A;OICI;FR;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "retry-inherit-only", initial: "O:BAD:P(A;OICIIO;FA;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "retry-wrong-inheritance", initial: "O:BAD:P(A;OI;FA;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "retry-duplicate-principal", initial: "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;SY)", wantOps: "read,write,read"},
		{name: "retry-deny-rule", initial: "O:BAD:P(D;OICI;FA;;;SY)(A;OICI;FA;;;BA)", wantOps: "read,write,read"},
		{name: "read-failure", initial: extraGrant, failAt: "read", wantOps: "read", wantErr: "injected initial ACL read failure"},
		{name: "repair-failure", initial: extraGrant, failAt: "write", wantOps: "read,write", wantErr: "injected ACL write failure"},
		{name: "read-back-failure", initial: extraGrant, failAt: "read-back", wantOps: "read,write,read", wantErr: "injected ACL read-back failure"},
		{name: "repair-not-applied", initial: extraGrant, failAt: "apply", wantOps: "read,write,read", wantErr: "runner directory ACL verification failed after repair"},
	} {
		t.Run("scripted/"+tc.name, func(t *testing.T) {
			script := `$ErrorActionPreference = 'Stop'
$runner = Join-Path $PSScriptRoot 'runner'
New-Item -ItemType Directory -Path "$runner\bin" -Force | Out-Null
Set-Content -LiteralPath "$runner\run.cmd" -Value 'fixture'
Set-Content -LiteralPath "$runner\bin\Runner.Listener.exe" -Value 'fixture'
if ($env:SANDRUN_CACHE_DIRECTORY) {
  $path = Join-Path $runner $env:SANDRUN_CACHE_DIRECTORY
  Remove-Item -LiteralPath $path
  New-Item -ItemType Directory -Path $path | Out-Null
}
$script:descriptor = $env:SANDRUN_ACL_INITIAL
$script:operations = @()
function Invoke-WebRequest {
  $script:operations += 'download'
  throw 'injected download failure'
}
function Get-Acl($LiteralPath) {
  $script:operations += 'read'
  if ($env:SANDRUN_ACL_FAIL_AT -eq 'read') { throw 'injected initial ACL read failure' }
  if ($env:SANDRUN_ACL_FAIL_AT -eq 'read-back' -and $script:operations.Count -gt 1) {
    throw 'injected ACL read-back failure'
  }
  $result = [System.Security.AccessControl.DirectorySecurity]::new()
  $result.SetSecurityDescriptorSddlForm($script:descriptor)
  return $result
}
function Set-Acl($LiteralPath, $AclObject) {
  $script:operations += 'write'
  if ($env:SANDRUN_ACL_FAIL_AT -eq 'write') { throw 'injected ACL write failure' }
  if ($env:SANDRUN_ACL_FAIL_AT -ne 'apply') {
    $script:descriptor = $AclObject.GetSecurityDescriptorSddlForm('Owner, Access')
  }
}
try {
` + fixtureWindowsInstallScript() + `
  Write-Output 'Windows ACL assertions passed'
} finally {
  Write-Output ('ACL operations: ' + ($script:operations -join ','))
}
`
			out, err := runWindowsACLTestScript(t, script,
				"SANDRUN_ACL_INITIAL="+tc.initial,
				"SANDRUN_ACL_FAIL_AT="+tc.failAt,
				"SANDRUN_CACHE_DIRECTORY="+tc.dirPath,
			)
			if !strings.Contains(out, "ACL operations: "+tc.wantOps+"\n") {
				t.Fatalf("expected ACL operations %q: %v\n%s", tc.wantOps, err, out)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(out, tc.wantErr) || strings.Contains(out, "Windows ACL assertions passed") {
					t.Fatalf("expected ACL error %q: %v\n%s", tc.wantErr, err, out)
				}
				return
			}
			if err != nil || !strings.Contains(out, "Windows ACL assertions passed") {
				t.Fatalf("Windows runner ACL test did not reach its final assertion: %v\n%s", err, out)
			}
		})
	}

	// The installer pairs the release asset with the checksum of the guest
	// architecture. Run it once per architecture with the fixture archive's
	// digest in place of that architecture's checksum only, so a wrong asset
	// name, a wrong download URI or a swapped checksum fails the matching case.
	// The expected URIs and platform keys are literals, not derived from the
	// installer script under test.
	releaseURL := "https://github.com/actions/runner/releases/download/v" + RunnerVersion + "/"
	for _, tc := range []struct {
		name      string
		platform  string
		w6432     string
		native    string
		wantAsset string
	}{
		{name: "amd64-wow64", platform: "win-x64", w6432: "AMD64", native: "x86", wantAsset: "actions-runner-win-x64-" + RunnerVersion + ".zip"},
		{name: "amd64-native", platform: "win-x64", native: "AMD64", wantAsset: "actions-runner-win-x64-" + RunnerVersion + ".zip"},
		{name: "arm64-wow64", platform: "win-arm64", w6432: "ARM64", native: "x86", wantAsset: "actions-runner-win-arm64-" + RunnerVersion + ".zip"},
		{name: "arm64-native", platform: "win-arm64", native: "ARM64", wantAsset: "actions-runner-win-arm64-" + RunnerVersion + ".zip"},
	} {
		t.Run("arch/"+tc.name, func(t *testing.T) {
			script := `$ErrorActionPreference = 'Stop'
$env:TEMP = $PSScriptRoot
if ($env:SANDRUN_TEST_W6432) { $env:PROCESSOR_ARCHITEW6432 = $env:SANDRUN_TEST_W6432 }
else { Remove-Item -Path Env:PROCESSOR_ARCHITEW6432 -ErrorAction SilentlyContinue }
$env:PROCESSOR_ARCHITECTURE = $env:SANDRUN_TEST_NATIVE
$runner = Join-Path $PSScriptRoot 'runner'
$source = Join-Path $PSScriptRoot 'source'
$fixture = Join-Path $PSScriptRoot 'fixture.zip'
New-Item -ItemType Directory -Path "$source\bin" -Force | Out-Null
Set-Content -LiteralPath "$source\run.cmd" -Value 'fixture script'
Set-Content -LiteralPath "$source\bin\Runner.Listener.exe" -Value 'fixture listener'
Compress-Archive -LiteralPath "$source\run.cmd", "$source\bin" -DestinationPath $fixture
$fixtureHash = (Get-FileHash -LiteralPath $fixture).Hash.ToLowerInvariant()
$script:downloads = @()
function Invoke-WebRequest {
  param([switch] $UseBasicParsing, [string] $Uri, [string] $OutFile)
  $script:downloads += $Uri
  if ($Uri -ne $env:SANDRUN_TEST_EXPECTED_URI) { throw "unexpected download URI: $Uri" }
  if ((Split-Path -Leaf $OutFile) -ne $env:SANDRUN_TEST_EXPECTED_ASSET) { throw "unexpected download file: $OutFile" }
  Copy-Item -LiteralPath $fixture -Destination $OutFile
}
# A compliant runner directory ACL keeps this case away from NTFS and elevation.
function Get-Acl($LiteralPath) {
  $result = [System.Security.AccessControl.DirectorySecurity]::new()
  $result.SetSecurityDescriptorSddlForm('O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)')
  return $result
}
function Set-Acl { throw 'compliant ACL attempted a write' }
` + fixtureWindowsInstallScriptFor(t, tc.platform) + `
if ($script:downloads.Count -ne 1) { throw "expected one download, got $($script:downloads.Count)" }
if (-not (Test-Path -LiteralPath "$runner\run.cmd" -PathType Leaf) -or
    -not (Test-Path -LiteralPath "$runner\bin\Runner.Listener.exe" -PathType Leaf)) {
  throw 'installer did not extract the runner files'
}
Write-Output 'Windows architecture assertions passed'
`
			out, err := runWindowsACLTestScript(t, script,
				"SANDRUN_TEST_W6432="+tc.w6432,
				"SANDRUN_TEST_NATIVE="+tc.native,
				"SANDRUN_TEST_EXPECTED_URI="+releaseURL+tc.wantAsset,
				"SANDRUN_TEST_EXPECTED_ASSET="+tc.wantAsset,
			)
			if err != nil || !strings.Contains(out, "Windows architecture assertions passed") {
				t.Fatalf("Windows %s installer did not reach its final assertion: %v\n%s", tc.platform, err, out)
			}
		})
	}

	for _, scenario := range []string{"fresh", "retry", "cached"} {
		t.Run("ntfs/"+scenario, func(t *testing.T) {
			script := `$ErrorActionPreference = 'Stop'
$principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { exit 77 }
$env:TEMP = $PSScriptRoot
$env:PROCESSOR_ARCHITEW6432 = 'AMD64'
$runner = Join-Path $PSScriptRoot 'runner'
$source = Join-Path $PSScriptRoot 'source'
$fixture = Join-Path $PSScriptRoot 'fixture.zip'
if ($env:SANDRUN_ACL_SCENARIO -ne 'fresh') { $source = $runner }
New-Item -ItemType Directory -Path "$source\bin" -Force | Out-Null
Set-Content -LiteralPath "$source\run.cmd" -Value 'fixture script'
Set-Content -LiteralPath "$source\bin\Runner.Listener.exe" -Value 'fixture listener'
$startHash = (Get-FileHash -LiteralPath "$source\run.cmd").Hash
$listenerHash = (Get-FileHash -LiteralPath "$source\bin\Runner.Listener.exe").Hash
if ($env:SANDRUN_ACL_SCENARIO -eq 'retry') {
  & icacls.exe $runner /grant '*S-1-1-0:(OI)(CI)F' | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'could not seed the Everyone grant' }
} elseif ($env:SANDRUN_ACL_SCENARIO -eq 'cached') {
  $acl = Get-Acl -LiteralPath $runner
  $acl.SetSecurityDescriptorSddlForm('O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)', 'Owner, Access')
  Set-Acl -LiteralPath $runner -AclObject $acl
  function Set-Acl { throw 'compliant cache attempted an ACL write' }
} else {
  Compress-Archive -LiteralPath "$source\run.cmd", "$source\bin" -DestinationPath $fixture
  $fixtureHash = (Get-FileHash -LiteralPath $fixture).Hash.ToLowerInvariant()
}
function Invoke-WebRequest {
  param([switch] $UseBasicParsing, [string] $Uri, [string] $OutFile)
  if ($env:SANDRUN_ACL_SCENARIO -ne 'fresh') { throw 'reuse attempted a download' }
  Copy-Item -LiteralPath $fixture -Destination $OutFile
}
` + fixtureWindowsInstallScript() + `
if ((Get-FileHash -LiteralPath "$runner\run.cmd").Hash -ne $startHash -or
    (Get-FileHash -LiteralPath "$runner\bin\Runner.Listener.exe").Hash -ne $listenerHash) {
  throw 'runner files changed'
}
$file = Join-Path $runner '.sandrun-jitconfig'
Set-Content -LiteralPath $file -Value 'non-secret fixture'
$directoryACL = Get-Acl -LiteralPath $runner
$sidType = [Security.Principal.SecurityIdentifier]
if (-not $directoryACL.AreAccessRulesProtected -or $directoryACL.GetOwner($sidType).Value -ne 'S-1-5-32-544') {
  throw 'runner directory ACL inherits from its parent or has an unexpected owner'
}
foreach ($acl in @($directoryACL, (Get-Acl -LiteralPath $file))) {
  $rules = $acl.GetAccessRules($true, $true, $sidType)
  $sids = @($rules | ForEach-Object { $_.IdentityReference.Value } | Sort-Object)
  if (($sids -join ',') -ne 'S-1-5-18,S-1-5-32-544') { throw "unexpected ACL principals: $sids" }
  foreach ($rule in $rules) {
    if ($rule.AccessControlType -ne 'Allow' -or $rule.FileSystemRights -ne 'FullControl') {
      throw "unexpected ACL rule: $rule"
    }
  }
}
Write-Output 'Windows ACL assertions passed'
`
			out, err := runWindowsACLTestScript(t, script, "SANDRUN_ACL_SCENARIO="+scenario)
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 77 {
				t.Skip("Windows ACL test requires an elevated PowerShell process")
			}
			if err != nil || !strings.Contains(out, "Windows ACL assertions passed") {
				t.Fatalf("Windows runner ACL test did not reach its final assertion: %v\n%s", err, out)
			}
		})
	}
}

// fixtureWindowsInstallScript is the installer fixture for the x64 archive.
func fixtureWindowsInstallScript() string {
	return fixtureWindowsInstallScriptFor(nil, "win-x64")
}

// fixtureWindowsInstallScriptFor returns the installer with its runner
// directory under the fixture directory and the checksum of platform
// ("win-x64" or "win-arm64") replaced by the fixture archive digest. The
// checksum of the other architecture stays the pinned release value. A non-nil
// t makes a missing replacement fail the test.
func fixtureWindowsInstallScriptFor(t *testing.T, platform string) string {
	if t != nil {
		t.Helper()
	}
	sum := runnerSHA256[platform]
	install := strings.Replace(windowsInstallScript(), "'"+windowsRunnerDir+"'", `(Join-Path $PSScriptRoot 'runner')`, 1)
	if t != nil && (sum == "" || strings.Count(install, "'"+sum+"'") != 1) {
		t.Fatalf("installer script does not hold the %s checksum exactly once", platform)
	}
	return strings.Replace(install, "'"+sum+"'", "$fixtureHash", 1)
}

// windowsACLTestScriptTimeout bounds one PowerShell fixture script. t.Context()
// is canceled only after the test function returns, so a hung script would
// otherwise block until the go test package timeout.
const windowsACLTestScriptTimeout = 2 * time.Minute

// windowsACLTestWaitDelay bounds how long the test waits for output pipes after
// the script process is killed, for example when a grandchild process inherits
// them.
const windowsACLTestWaitDelay = 5 * time.Second

func runWindowsACLTestScript(t *testing.T, script string, env ...string) (string, error) {
	t.Helper()
	return runWindowsACLTestScriptWithin(t, windowsACLTestScriptTimeout, script, env...)
}

// runWindowsACLTestScriptWithin runs script in Windows PowerShell and returns its
// combined output. When timeout expires, it kills the script and returns an
// error that names the test and script path, together with the captured output.
func runWindowsACLTestScriptWithin(t *testing.T, timeout time.Duration, script string, env ...string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test-runner-acl.ps1")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path)
	cmd.Env = append(os.Environ(), env...)
	cmd.WaitDelay = windowsACLTestWaitDelay
	out, err := cmd.CombinedOutput()
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("PowerShell script %s for %s did not finish within %s: %w", path, t.Name(), timeout, errors.Join(ctx.Err(), err))
	}
	return text, err
}

// TestRunWindowsACLTestScriptTimeout proves that a stalled script fails with a
// bounded, descriptive error that keeps the output captured before the stall.
func TestRunWindowsACLTestScriptTimeout(t *testing.T) {
	t.Parallel()
	const stalled = "Write-Output 'before stall'\nStart-Sleep -Seconds 120\nWrite-Output 'after stall'\n"
	start := time.Now()
	out, err := runWindowsACLTestScriptWithin(t, 3*time.Second, stalled)
	if elapsed := time.Since(start); elapsed > time.Minute {
		t.Fatalf("stalled script was not bounded by the deadline: %s", elapsed)
	}
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a deadline error, got %v\n%s", err, out)
	}
	if !strings.Contains(err.Error(), "test-runner-acl.ps1") || !strings.Contains(err.Error(), t.Name()) {
		t.Fatalf("deadline error must name the script and test: %v", err)
	}
	if !strings.Contains(out, "before stall") || strings.Contains(out, "after stall") {
		t.Fatalf("expected only the output written before the stall: %q", out)
	}
}
