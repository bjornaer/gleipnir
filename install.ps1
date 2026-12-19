# irm https://github.com/bjornaer/gleipnir/releases/latest/download/install.ps1 | iex
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # drawing the bar makes downloads many times slower in PowerShell 5.1

$OpenCodeVersion = '2.3.0'
$Repo = 'https://github.com/bjornaer/gleipnir/releases/latest/download'
$Bin = Join-Path $HOME '.opencode\bin' # same layout as on Unix; gleip looks here for opencode

$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$tmp = Join-Path ([IO.Path]::GetTempPath()) ([Guid]::NewGuid())
New-Item -ItemType Directory -Force -Path $tmp, $Bin | Out-Null

try {
    # gleip, verified against the release checksums
    $asset = "gleip-windows-$arch.exe"
    Invoke-WebRequest "$Repo/$asset" -OutFile "$tmp\$asset" -UseBasicParsing
    # Through a file: GitHub serves it as binary, so .Content would be bytes, not text
    Invoke-WebRequest "$Repo/checksums.txt" -OutFile "$tmp\checksums.txt" -UseBasicParsing
    $want = (Get-Content "$tmp\checksums.txt" | Where-Object { $_ -match " $([regex]::Escape($asset))$" }) -replace ' .*', ''
    # Not Get-FileHash: it's missing when PowerShell 7 starts 5.1, as gleip --update can
    $got = [BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash([IO.File]::ReadAllBytes("$tmp\$asset"))) -replace '-', ''
    if (-not $want -or $got -ne $want) { throw "checksum mismatch for $asset" }
    # A running exe can't be overwritten on Windows but can be renamed (gleip --update runs from it)
    Remove-Item "$Bin\gleip.exe.old" -Force -ErrorAction SilentlyContinue
    if (Test-Path "$Bin\gleip.exe") { Move-Item "$Bin\gleip.exe" "$Bin\gleip.exe.old" -Force }
    Copy-Item "$tmp\$asset" "$Bin\gleip.exe" -Force

    # OpenCode has no PowerShell installer: fetch its npm package, verified against npm's sha512
    $ocArch = if ($arch -eq 'arm64') { 'arm64' } else { 'x64' }
    $meta = Invoke-RestMethod "https://registry.npmjs.org/@opencode%2fcli-windows-$ocArch/$OpenCodeVersion"
    Invoke-WebRequest $meta.dist.tarball -OutFile "$tmp\oc.tgz" -UseBasicParsing
    $sha = [Convert]::ToBase64String([Security.Cryptography.SHA512]::Create().ComputeHash([IO.File]::ReadAllBytes("$tmp\oc.tgz")))
    if ("sha512-$sha" -cne $meta.dist.integrity) { throw 'checksum mismatch for opencode' }
    tar -xzf "$tmp\oc.tgz" -C $tmp
    Copy-Item "$tmp\package\bin\opencode.exe" "$Bin\opencode.exe" -Force

    # VS Code users get OpenCode's extension, which reads the same config gleip setup writes
    if (Get-Command code -ErrorAction SilentlyContinue) { code --install-extension sst-dev.opencode | Out-Null }
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $Bin) {
    [Environment]::SetEnvironmentVariable('Path', "$userPath;$Bin", 'User')
}
& "$Bin\gleip.exe" --help
Write-Host "gleip installed to $Bin. Open a new terminal, then run: gleip setup"
Write-Host "Run gleip --help anytime to see this again."
