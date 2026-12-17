#!/bin/sh
# shellcheck shell=sh
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612160807-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  install-bsd.sh
# @@Description      :  BSD installer for the wthr weather service (FreeBSD/OpenBSD/NetBSD, rc.d)
# @@Changelog        :  Bring script into CasjaysDev header and lint compliance
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  yes
# @@Template         :  shell/sh
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
VERSION="202612160807-git"
: "$VERSION"
# install-bsd.sh - BSD installer for the wthr weather service
# Supports: FreeBSD, OpenBSD, NetBSD with rc.d

PROJECTNAME="wthr"
GITHUB_REPO="webappsgo/wthr"
RELEASE_VERSION="latest"

echo "=== wthr Weather Service Installer for BSD ==="

# Detect architecture
ARCH=$(uname -m)
case $ARCH in
  amd64 | x86_64) ARCH="amd64" ;;
  arm64 | aarch64) ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $ARCH"
    exit 1
    ;;
esac

echo "Architecture: $ARCH"

# Detect BSD variant
BSD_VARIANT=$(uname -s)
echo "BSD variant: $BSD_VARIANT"

# Check if running as root
if [ "$(id -u)" -eq 0 ]; then
  IS_ROOT=true
  BIN_DIR="/usr/local/bin"
  CONFIG_DIR="/usr/local/etc/webappsgo/${PROJECTNAME}"
  DATA_DIR="/var/db/webappsgo/${PROJECTNAME}"
  LOG_DIR="/var/log/webappsgo/${PROJECTNAME}"
else
  IS_ROOT=false
  BIN_DIR="$HOME/.local/bin"
  CONFIG_DIR="$HOME/.config/webappsgo/${PROJECTNAME}"
  DATA_DIR="$HOME/.local/share/webappsgo/${PROJECTNAME}"
  LOG_DIR="$HOME/.local/log/webappsgo/${PROJECTNAME}"
fi

echo "Install mode: $([ "$IS_ROOT" = "true" ] && echo "System (root)" || echo "User")"

mkdir -p "$BIN_DIR"

# Download binary
echo "Downloading ${PROJECTNAME}-bsd-${ARCH}..."
DOWNLOAD_URL="https://github.com/${GITHUB_REPO}/releases/${RELEASE_VERSION}/download/${PROJECTNAME}-bsd-${ARCH}"

if command -v fetch >/dev/null 2>&1; then
  fetch -o "${BIN_DIR}/${PROJECTNAME}" "$DOWNLOAD_URL"
elif command -v curl >/dev/null 2>&1; then
  curl -L -o "${BIN_DIR}/${PROJECTNAME}" "$DOWNLOAD_URL"
elif command -v wget >/dev/null 2>&1; then
  wget -O "${BIN_DIR}/${PROJECTNAME}" "$DOWNLOAD_URL"
else
  echo "Error: fetch, curl, or wget required"
  exit 1
fi

chmod +x "${BIN_DIR}/${PROJECTNAME}"
echo "✓ Binary installed to ${BIN_DIR}/${PROJECTNAME}"

# The binary owns rc.d configuration, privilege handling, and service startup.
"${BIN_DIR}/${PROJECTNAME}" --service --install

# Print summary
echo
echo "════════════════════════════════════════"
echo "✅ Installation Complete!"
echo "════════════════════════════════════════"
echo
echo "Binary:  ${BIN_DIR}/${PROJECTNAME}"
echo "Config:  ${CONFIG_DIR}"
echo "Data:    ${DATA_DIR}"
echo "Logs:    ${LOG_DIR}"
echo
echo "To access the service:"
echo "  http://localhost"
echo
echo "For more information:"
echo "  ${PROJECTNAME} --help"
echo "  ${PROJECTNAME} --version"
echo

# ex: ts=2 sw=2 et filetype=sh
