# SPDX-License-Identifier: FSL-1.1-ALv2
$ErrorActionPreference = 'Stop'
$certFile = Join-Path $env:RUNNER_TEMP 'signing.pfx'
$source = Join-Path $env:RUNNER_TEMP 'unsigned'
$destination = Join-Path $env:RUNNER_TEMP 'signed/ownsand-agent'
New-Item -ItemType Directory -Path $destination -Force | Out-Null
$kit = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits/10/bin'
$tool = Get-ChildItem "$kit/*/x64/signtool.exe" | Sort-Object FullName -Descending | Select-Object -First 1
if (!$tool) { throw 'SignTool is missing from the Windows SDK.' }
$certificates = @()
try {
    [IO.File]::WriteAllBytes($certFile, [Convert]::FromBase64String($env:WINDOWS_SIGNING_PFX))
    $password = ConvertTo-SecureString $env:WINDOWS_SIGNING_PASSWORD -AsPlainText -Force
    $certificates = @(Import-PfxCertificate -FilePath $certFile -CertStoreLocation Cert:\CurrentUser\My -Password $password)
    $identities = @($certificates | Where-Object HasPrivateKey)
    if ($identities.Count -ne 1) { throw 'Expected one Authenticode signing identity.' }
    foreach ($arch in @('amd64', 'arm64')) {
        $asset = "ownsand-agent-windows-$arch-setup.exe"
        $file = Join-Path $destination $asset
        Copy-Item -LiteralPath (Join-Path $source $asset) -Destination $file
        & $tool.FullName sign /sha1 $identities[0].Thumbprint /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 $file
        if ($LASTEXITCODE -ne 0) { throw "Signing failed for $asset." }
        & $tool.FullName verify /pa /tw $file
        if ($LASTEXITCODE -ne 0) { throw "Signature verification failed for $asset." }
    }
} finally {
    Remove-Item -LiteralPath $certFile -Force -ErrorAction SilentlyContinue
    foreach ($certificate in $certificates) {
        if ($certificate.HasPrivateKey) { Remove-Item -LiteralPath "Cert:\CurrentUser\My\$($certificate.Thumbprint)" -DeleteKey }
    }
}
