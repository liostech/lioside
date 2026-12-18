# Package lioside for Windows into a self-contained .zip (with lioside.exe, liosim_native.dll, LICENSE, NOTICE)
# and an optional signed MyGo auto-updater archive & manifest.
# Usage: pwsh scripts/package-windows.ps1 -Arch amd64 -Version v0.1.0 -DistDir dist

param(
    [string]$Arch = "amd64",
    [string]$Version = "0.1.0",
    [string]$DistDir = "dist"
)

$ErrorActionPreference = "Stop"

$CleanVer = $Version.TrimStart("v")
$TagVer = "v$CleanVer"
$UpdateRepo = if ($env:UPDATE_REPO) { $env:UPDATE_REPO } else { "liostech/lioside" }

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$OutDir = Join-Path $RootDir $DistDir
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$StageDir = Join-Path ([System.IO.Path]::GetTempPath()) ("lioside-win-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $StageDir | Out-Null

try {
    $UpdatePubKey = $env:LIOSIDE_UPDATE_PUBLIC_KEY
    if (-not $UpdatePubKey -and $env:MYGO_UPDATER_PRIVATE_KEY) {
        Push-Location $RootDir
        try {
            $UpdatePubKey = (& go run ./cmd/update-tool pubkey).Trim()
        } finally {
            Pop-Location
        }
    }

    $LdFlags = "-H=windowsgui -s -w -X main.appVersion=$CleanVer -X github.com/egoist/mygo.packageName=lioside -X github.com/egoist/mygo.packageVersion=$CleanVer -X github.com/egoist/mygo.packageIdentifier=dev.liostech.lioside"
    if ($UpdatePubKey) {
        $FeedUrl = "https://github.com/$UpdateRepo/releases/latest/download/update-windows-$Arch.json"
        $LdFlags = "$LdFlags -X github.com/egoist/mygo.packageUpdateFeed=$FeedUrl -X github.com/egoist/mygo.packageUpdateKey=$UpdatePubKey"
        Write-Host "==> Auto-updater enabled (feed=$FeedUrl)"
    }

    $PkgName = "lioside-$Version-windows-$Arch"
    $PkgDir = Join-Path $StageDir $PkgName
    New-Item -ItemType Directory -Force -Path $PkgDir | Out-Null

    Write-Host "==> Building lioside (windows/$Arch, version=$Version)..."
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = $Arch
    & go build -trimpath "-ldflags=$LdFlags" -o (Join-Path $PkgDir "lioside.exe") (Join-Path $RootDir "cmd/lioside")
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }

    # Build & bundle native Rust Lioslab SoC engine (liosim_native.dll) if cargo is present
    if (Get-Command cargo -ErrorAction SilentlyContinue) {
        $RustTarget = if ($Arch -eq "arm64") { "aarch64-pc-windows-msvc" } else { "x86_64-pc-windows-msvc" }
        Write-Host "==> Building native Rust simulator library ($RustTarget)..."
        $ManifestPath = Join-Path $RootDir "modules/liosim/rust/Cargo.toml"
        & cargo build --release --target $RustTarget --manifest-path $ManifestPath
        if ($LASTEXITCODE -eq 0) {
            $DllPath = Join-Path $RootDir "modules/liosim/rust/target/$RustTarget/release/liosim_native.dll"
            if (Test-Path $DllPath) {
                Copy-Item $DllPath (Join-Path $PkgDir "liosim_native.dll")
                Write-Host "==> Bundled liosim_native.dll"
            }
        } else {
            Write-Warning "cargo build for $RustTarget failed; app will fall back to wazero WASM runtime."
        }
    }

    Copy-Item (Join-Path $RootDir "LICENSE") (Join-Path $PkgDir "LICENSE")
    Copy-Item (Join-Path $RootDir "NOTICE") (Join-Path $PkgDir "NOTICE")

    # Optional Authenticode signing when WINDOWS_CERT_PFX_BASE64 & WINDOWS_CERT_PASSWORD are provided
    if ($env:WINDOWS_CERT_PFX_BASE64 -and $env:WINDOWS_CERT_PASSWORD) {
        $SignTool = Get-Command signtool.exe -ErrorAction SilentlyContinue
        if (-not $SignTool) {
            $Found = Get-ChildItem "C:\Program Files (x86)\Windows Kits\10\bin\*\x64\signtool.exe" -ErrorAction SilentlyContinue | Sort-Object FullName -Descending | Select-Object -First 1
            if ($Found) { $SignTool = $Found.FullName }
        } else {
            $SignTool = $SignTool.Source
        }
        if ($SignTool) {
            $PfxPath = Join-Path $StageDir "codesign.pfx"
            [IO.File]::WriteAllBytes($PfxPath, [Convert]::FromBase64String($env:WINDOWS_CERT_PFX_BASE64))
            $FilesToSign = @((Join-Path $PkgDir "lioside.exe"))
            if (Test-Path (Join-Path $PkgDir "liosim_native.dll")) {
                $FilesToSign += (Join-Path $PkgDir "liosim_native.dll")
            }
            foreach ($f in $FilesToSign) {
                Write-Host "==> Signing $(Split-Path -Leaf $f)..."
                & $SignTool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /f $PfxPath /p $env:WINDOWS_CERT_PASSWORD $f
                if ($LASTEXITCODE -ne 0) { throw "signtool failed for $f (exit $LASTEXITCODE)" }
            }
            Remove-Item $PfxPath -Force -ErrorAction SilentlyContinue
        } else {
            Write-Warning "WINDOWS_CERT_PFX_BASE64 is set, but signtool.exe was not found."
        }
    }

    $ZipOut = Join-Path $OutDir "$PkgName.zip"
    if (Test-Path $ZipOut) { Remove-Item $ZipOut -Force }
    Compress-Archive -Path $PkgDir -DestinationPath $ZipOut -CompressionLevel Optimal
    Write-Host "==> Created $ZipOut"

    # Auto-updater payload containing lioside.exe (and liosim_native.dll if present) at root
    $UpdateZip = Join-Path $OutDir "$PkgName-update.zip"
    if (Test-Path $UpdateZip) { Remove-Item $UpdateZip -Force }
    $UpdateFiles = @((Join-Path $PkgDir "lioside.exe"))
    $BundledDll = Join-Path $PkgDir "liosim_native.dll"
    if (Test-Path $BundledDll) { $UpdateFiles += $BundledDll }
    Compress-Archive -Path $UpdateFiles -DestinationPath $UpdateZip -CompressionLevel Optimal
    Write-Host "==> Created $UpdateZip"

    if ($env:MYGO_UPDATER_PRIVATE_KEY) {
        $ArchiveUrl = "https://github.com/$UpdateRepo/releases/download/$TagVer/$PkgName-update.zip"
        $ManifestOut = Join-Path $OutDir "update-windows-$Arch.json"
        Push-Location $RootDir
        try {
            Remove-Item Env:GOOS -ErrorAction SilentlyContinue
            Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
            & go run ./cmd/update-tool sign `
                -archive $UpdateZip `
                -version $CleanVer `
                -url $ArchiveUrl `
                -changelog (Join-Path $RootDir "CHANGELOG.md") `
                -out $ManifestOut
            if ($LASTEXITCODE -ne 0) { throw "update-tool sign failed" }
        } finally {
            Pop-Location
        }
    }
} finally {
    Remove-Item -Recurse -Force $StageDir -ErrorAction SilentlyContinue
}
