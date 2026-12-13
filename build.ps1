param([string]$Version = "v0.1.0")
$ErrorActionPreference = "Stop"

if (Test-Path dist) { Remove-Item dist -Recurse -Force }
New-Item -ItemType Directory dist | Out-Null

$targets = @("windows/amd64", "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64")
$env:CGO_ENABLED = "0"

foreach ($t in $targets) {
    $os, $arch = $t.Split("/")
    $name = "overload-$Version-$os-$arch"
    if ($os -eq "windows") { $name += ".exe" }
    Write-Host "building $name"
    $env:GOOS = $os
    $env:GOARCH = $arch
    go build -trimpath -ldflags="-s -w" -o "dist/$name" ./cmd/overload
    if ($LASTEXITCODE -ne 0) { throw "build failed for $t" }
}

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
Write-Host "done! files are in dist/"
