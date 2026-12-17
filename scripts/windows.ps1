# wthr Weather Service - Windows Installer
# PowerShell installation script with Windows Service support

param(
    [string]$Version = "latest",
    [string]$InstallDir = "$env:ProgramFiles\webappsgo\wthr",
    [string]$DataDir = "$env:ProgramData\webappsgo\wthr",
    [switch]$InstallService
)

$ErrorActionPreference = "Stop"

Write-Host "🌤️  wthr Weather Service - Windows Installer" -ForegroundColor Cyan
Write-Host ""

# Detect architecture
$Arch = if ([Environment]::Is64BitOperatingSystem) { "amd64" } else { "386" }
$IsARM = $false

# Check if ARM64
try {
    $ProcessorInfo = Get-WmiObject -Class Win32_Processor
    if ($ProcessorInfo.Architecture -eq 12) {
        $Arch = "arm64"
        $IsARM = $true
    }
} catch {}

Write-Host "✓ Detected: windows/$Arch" -ForegroundColor Green

# Get latest version
$Repo = "webappsgo/wthr"
if ($Version -eq "latest") {
    Write-Host "🔍 Fetching latest version..."
    try {
        $LatestRelease = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest"
        $Version = $LatestRelease.tag_name
    } catch {
        Write-Host "❌ Failed to fetch latest version" -ForegroundColor Red
        exit 1
    }
}

Write-Host "✓ Version: $Version" -ForegroundColor Green

# Construct download URL
$BinaryFile = "wthr-windows-$Arch.exe"
$DownloadUrl = "https://github.com/$Repo/releases/download/$Version/$BinaryFile"

Write-Host "📥 Downloading from: $DownloadUrl"

# Create temp directory
$TempDir = [System.IO.Path]::GetTempPath() + [System.Guid]::NewGuid().ToString()
New-Item -ItemType Directory -Path $TempDir | Out-Null
$TempFile = Join-Path $TempDir $BinaryFile

try {
    # Download binary
    Invoke-WebRequest -Uri $DownloadUrl -OutFile $TempFile
    Write-Host "✓ Downloaded successfully" -ForegroundColor Green

    if (!(Test-Path $InstallDir)) {
        New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    }

    # Install binary
    $DestFile = Join-Path $InstallDir "wthr.exe"
    Write-Host "📦 Installing to $DestFile..."
    Copy-Item $TempFile $DestFile -Force

    # Add to PATH if not already there
    $CurrentPath = [Environment]::GetEnvironmentVariable("Path", "Machine")
    if ($CurrentPath -notlike "*$InstallDir*") {
        Write-Host "🔧 Adding to system PATH..."
        [Environment]::SetEnvironmentVariable(
            "Path",
            "$CurrentPath;$InstallDir",
            "Machine"
        )
    }

    Write-Host ""
    Write-Host "✅ Installation complete!" -ForegroundColor Green
    Write-Host ""

    if ($InstallService) {
        Write-Host "Installing Windows Service..."
        & $DestFile --service --install
        if ($LASTEXITCODE -ne 0) {
            throw "The binary could not install the Windows service (exit $LASTEXITCODE)."
        }
    } else {
        Write-Host "Run: wthr.exe --help"
        Write-Host "To install the Windows Service, rerun with -InstallService from an elevated prompt."
    }
} finally {
    # Cleanup
    if (Test-Path $TempDir) {
        Remove-Item -Recurse -Force $TempDir
    }
}
