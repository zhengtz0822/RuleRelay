param([Parameter(Mandatory = $true)][string] $Destination)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
[System.IO.Directory]::CreateDirectory($Destination) | Out-Null
$cache = Join-Path (Split-Path -Parent $Destination) 'tun-download'
[System.IO.Directory]::CreateDirectory($cache) | Out-Null

function Get-VerifiedArchive($Name, $Url, $Hash) {
    $target = Join-Path $cache $Name
    if (-not (Test-Path -LiteralPath $target) -or (Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -ine $Hash) {
        Invoke-WebRequest -Uri $Url -UseBasicParsing -OutFile $target -TimeoutSec 120
    }
    if ((Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -ine $Hash) { throw "Unexpected SHA-256 for $Name" }
    return $target
}

function Copy-ArchiveEntry($Archive, $Entry, $Name) {
    $zip = [System.IO.Compression.ZipFile]::OpenRead($Archive)
    try {
        $item = $zip.GetEntry($Entry)
        if ($null -eq $item) { throw "Missing archive entry $Entry" }
        [System.IO.Compression.ZipFileExtensions]::ExtractToFile($item, (Join-Path $Destination $Name), $true)
    } finally { $zip.Dispose() }
}

$mihomo = Get-VerifiedArchive 'mihomo.zip' 'https://github.com/MetaCubeX/mihomo/releases/download/v1.19.34/mihomo-windows-amd64-v1-v1.19.34.zip' '703e325bfeee582f874b06d054eaae55ab7c194645d1835411685aafa85da5ea'
$wintun = Get-VerifiedArchive 'wintun.zip' 'https://www.wintun.net/builds/wintun-0.14.1.zip' '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51'
$source = Get-VerifiedArchive 'mihomo-source.tar.gz' 'https://codeload.github.com/MetaCubeX/mihomo/tar.gz/refs/tags/v1.19.34' 'e3284a44f1052f1c454c90d418faa244516c2470bf232b455ea18fc4f5fa6028'
Copy-ArchiveEntry $mihomo 'mihomo-windows-amd64-v1.exe' 'mihomo.exe'
Copy-ArchiveEntry $wintun 'wintun/bin/amd64/wintun.dll' 'wintun.dll'
Copy-ArchiveEntry $wintun 'wintun/LICENSE.txt' 'Wintun-LICENSE.txt'
Copy-Item -LiteralPath $source -Destination (Join-Path $Destination 'Mihomo-v1.19.34-source.tar.gz') -Force
Invoke-WebRequest -Uri 'https://raw.githubusercontent.com/MetaCubeX/mihomo/v1.19.34/LICENSE' -UseBasicParsing -OutFile (Join-Path $Destination 'Mihomo-LICENSE.txt') -TimeoutSec 60
