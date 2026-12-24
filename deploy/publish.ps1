param([ValidateSet('client','receiver','all')][string]$Target='all')
$ErrorActionPreference='Stop'
$root=Split-Path -Parent $PSScriptRoot
$origTemp=$env:TEMP
$origTmp=$env:TMP
$origOS=$env:GOOS
$origArch=$env:GOARCH
$origCGO=$env:CGO_ENABLED
function Assert-BuildSucceeded { if ($LASTEXITCODE -ne 0) { throw "Build failed ($LASTEXITCODE)" } }
Push-Location -LiteralPath $root
try {
    $env:TEMP=(New-Item -ItemType Directory -Force -Path 'dist/build-tmp').FullName
    $env:TMP=$env:TEMP
    $env:GOARCH='amd64'
    $env:CGO_ENABLED='0'
    $env:GOOS='windows'
    if($Target -ne 'receiver') {
        $out=Join-Path $root 'dist/standalone/RuleRelay-Client-Windows-x64'
        if(Test-Path -LiteralPath "$out/data"){throw "Use a clean release directory without client data."}
        if(-not (Test-Path -LiteralPath 'client/desktop/obj/tun/mihomo.exe')){
            & ./client/desktop/PrepareTunCore.ps1 -Destination (Join-Path $root 'client/desktop/obj/tun')
        }
        dotnet publish ./client/desktop/RuleRelay.Desktop.csproj -c Release -m:1 "-p:OutputPath=$root\client\desktop\obj\standalone-build" -o $out
        Assert-BuildSucceeded
    }
    if($Target -ne 'client') {
        Push-Location -LiteralPath server/web
        try {
            npm ci
            Assert-BuildSucceeded
            npm run build
            Assert-BuildSucceeded
        } finally { Pop-Location }
        foreach($platform in 'windows','linux') {
            $env:GOOS=$platform
            $exe=if($platform -eq 'windows'){'RuleRelay-Receiver-Windows-x64/RuleRelay.Receiver.exe'}else{'RuleRelay-Receiver-Linux-x64/rulerelay-receiver'}
            $path=Join-Path "$root/dist/standalone" $exe
            if(Test-Path -LiteralPath (Join-Path (Split-Path -Parent $path) 'receiver-data')){ throw "Use a clean release directory without receiver data." }
            go build -trimpath -ldflags="-s -w" -o $path ./server/cmd/receiver
            Assert-BuildSucceeded
        }
    }
    $env:GOOS='windows'
    python ./deploy/package.py $Target
    Assert-BuildSucceeded
} finally {
    $env:TEMP=$origTemp
    $env:TMP=$origTmp
    $env:GOOS=$origOS
    $env:GOARCH=$origArch
    $env:CGO_ENABLED=$origCGO
    Pop-Location
}
