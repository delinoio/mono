# SPDX-License-Identifier: Apache-2.0
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    $binary = '@BINARY@'
    $version = '@VERSION@'
    if ($env:DELINO_INSTALL_VERSION) { $version = $env:DELINO_INSTALL_VERSION }
    if ($version -notmatch '\A[0-9]+\.[0-9]+\.[0-9]+\z') { throw 'Expected version X.Y.Z' }
    $cpu = $env:PROCESSOR_ARCHITEW6432
    if (!$cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
    $arch = switch ($cpu) {
        'AMD64' { 'amd64' }
        'ARM64' { 'arm64' }
        default { throw 'Expected Windows x64 or ARM64' }
    }
    $asset = "$binary-windows-$arch.exe"
    $base = "https://github.com/delinoio/mono/releases/download/@PACKAGE@%40$version"
    $dir = $env:DELINO_INSTALL_DIR
    if (!$dir) { $dir = Join-Path $HOME '.local/bin' }
    $dir = [IO.Directory]::CreateDirectory($dir).FullName
    $destination = Join-Path $dir "$binary.exe"
    $tmp = Join-Path $dir ([IO.Path]::GetRandomFileName())
    New-Item -Path $tmp -ItemType Directory | Out-Null
    try {
        if ($binary -eq 'ownsand-agent') {
            $manifest = Join-Path $tmp 'manifest'
            Invoke-WebRequest -UseBasicParsing -Uri '@MANIFEST@' -OutFile $manifest
            if ((Get-FileHash -LiteralPath $manifest -Algorithm SHA256).Hash -ne '@MANIFEST_HASH@') {
                throw 'The OwnSand manifest changed. Download the installer again.'
            }
            $digests = @{
@DIGESTS@
            }
            $expected = $digests["$version/windows-$arch"]
        } else {
            $sums = Join-Path $tmp 'sums'
            Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
            $entries = @(Get-Content -LiteralPath $sums | Where-Object {
                $_ -cmatch ('^[a-f0-9]{64}  ' + [regex]::Escape($asset) + '$')
            })
            if ($entries.Count -ne 1) { throw "No unique checksum for $asset" }
            $expected = $entries[0].Substring(0, 64)
        }
        if (!$expected) { throw "No checksum for $asset $version" }
        $file = Join-Path $tmp $asset
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $file
        if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $expected) {
            throw "SHA-256 mismatch for $asset"
        }
        if ([IO.File]::Exists($destination)) {
            [IO.File]::Replace($file, $destination, (Join-Path $tmp 'previous'))
        } else {
            [IO.File]::Move($file, $destination)
        }
        Write-Output "Installed $binary $version at $destination"
        if (($env:Path -split ';') -notcontains $dir) { Write-Output "Add $dir to PATH to run $binary." }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force
    }
}
