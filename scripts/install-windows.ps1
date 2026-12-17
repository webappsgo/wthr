# install-windows.ps1 - Windows installer for the wthr weather service
# Requires: PowerShell 5.0+, Administrator privileges for service installation
# Delegates Windows Service setup to the installed binary

param(
    [switch]$UserInstall = $false
)

$ErrorActionPreference = "Stop"

$ProjectName = "wthr"
$ProjectNameLower = "wthr"
$OrgName = "webappsgo"
$GitHubRepo = "webappsgo/wthr"
$Version = "latest"

Write-Host "=== wthr Weather Service Installer for Windows ===" -ForegroundColor Green

# Detect architecture
$Arch = if ([Environment]::Is64BitOperatingSystem) { "amd64" } else { "386" }
Write-Host "Architecture: $Arch"

# Check if running as administrator
$IsAdmin = ([Security.Principal.WindowsPrincipal] [Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

if (-not $UserInstall -and -not $IsAdmin) {
    Write-Host "Error: Administrator privileges required for system installation" -ForegroundColor Red
    Write-Host "Run PowerShell as Administrator or use -UserInstall flag" -ForegroundColor Yellow
    exit 1
}

# Determine installation paths
if ($UserInstall -or -not $IsAdmin) {
    $InstallMode = "User"
    $BinDir = "$env:LOCALAPPDATA\Programs\$OrgName\$ProjectName"
    $ConfigDir = "$env:APPDATA\$OrgName\$ProjectName"
    $DataDir = "$env:APPDATA\$OrgName\$ProjectName\data"
    $LogDir = "$env:APPDATA\$OrgName\$ProjectName\logs"
} else {
    $InstallMode = "System"
    $BinDir = "$env:ProgramFiles\$OrgName\$ProjectName"
    $ConfigDir = "$env:ProgramData\$OrgName\$ProjectName"
    $DataDir = "$env:ProgramData\$OrgName\$ProjectName\data"
    $LogDir = "$env:ProgramData\$OrgName\$ProjectName\logs"
}

Write-Host "Install mode: $InstallMode"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

# Download binary
Write-Host "Downloading ${ProjectNameLower}-windows-${Arch}.exe..."
$DownloadUrl = "https://github.com/$GitHubRepo/releases/$Version/download/${ProjectNameLower}-windows-${Arch}.exe"
$BinaryPath = "$BinDir\${ProjectNameLower}.exe"

try {
    Invoke-WebRequest -Uri $DownloadUrl -OutFile $BinaryPath
    Write-Host "✓ Binary downloaded to $BinaryPath" -ForegroundColor Green
} catch {
    Write-Host "Error downloading binary: $_" -ForegroundColor Red
    exit 1
}

# Add to PATH if user installation
if ($UserInstall -or -not $IsAdmin) {
    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if ($UserPath -notlike "*$BinDir*") {
        [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
        Write-Host "✓ Added to user PATH" -ForegroundColor Green
    }
}

# The binary owns Windows service registration and uses a Virtual Service Account.
if (-not $UserInstall -and $IsAdmin) {
    Write-Host "Installing Windows Service..."
    & $BinaryPath --service --install
    if ($LASTEXITCODE -ne 0) {
        throw "The binary could not install the Windows service (exit $LASTEXITCODE)."
    }
}

# Print summary
Write-Host ""
Write-Host "════════════════════════════════════════" -ForegroundColor Green
Write-Host "✅ Installation Complete!" -ForegroundColor Green
Write-Host "════════════════════════════════════════" -ForegroundColor Green
Write-Host ""
Write-Host "Binary:  $BinaryPath"
Write-Host "Config:  $ConfigDir"
Write-Host "Data:    $DataDir"
Write-Host "Logs:    $LogDir"
Write-Host ""
Write-Host "To access the service:"
Write-Host "  http://localhost"
Write-Host ""
Write-Host "For more information:"
Write-Host "  ${ProjectNameLower} --help"
Write-Host "  ${ProjectNameLower} --version"
Write-Host ""
