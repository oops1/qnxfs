# Сборка ifsmanager.exe без окна консоли, со значком и манифестом.
#   pwsh -File build.ps1 [-Arch amd64|arm64] [-Out ifsmanager.exe]
param(
    [string]$Arch = "amd64",
    [string]$Out = "ifsmanager.exe"
)
$ErrorActionPreference = "Stop"
Push-Location $PSScriptRoot
try {
    $syso = "rsrc_windows_$Arch.syso"
    go run ./tools/mksyso -icon icons/image.svg -arch $Arch -o $syso
    if ($LASTEXITCODE -ne 0) { throw "mksyso: код $LASTEXITCODE" }
    $env:GOOS = "windows"
    $env:GOARCH = $Arch
    go build -trimpath -ldflags "-H=windowsgui -s -w" -o $Out .
    if ($LASTEXITCODE -ne 0) { throw "go build: код $LASTEXITCODE" }
    Write-Host "собрано: $(Resolve-Path $Out)"
}
finally {
    Remove-Item -ErrorAction SilentlyContinue "rsrc_windows_$Arch.syso"
    Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
    Pop-Location
}
