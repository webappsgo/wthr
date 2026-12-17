#!/bin/bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612160807-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  install-macos.sh
# @@Description      :  macOS installer for the wthr weather service, installs as a launchd service
# @@Changelog        :  Bring script into CasjaysDev header and lint compliance
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  no
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
# install-macos.sh - macOS installer for the wthr weather service
# Installs as launchd service
VERSION="202612160807-git"
: "$VERSION"

set -eo pipefail

PROJECTNAME="wthr"
GITHUB_REPO="webappsgo/wthr"
RELEASE_VERSION="latest"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
NC='\033[0m'

echo -e "${GREEN}=== wthr Weather Service Installer for macOS ===${NC}"

# Detect architecture
ARCH=$(uname -m)
case $ARCH in
  x86_64) ARCH="amd64" ;;
  arm64) ARCH="arm64" ;;
  *)
    echo -e "${RED}Unsupported architecture: $ARCH${NC}"
    exit 1
    ;;
esac

echo "Architecture: $ARCH ($([ "$ARCH" = "arm64" ] && echo "Apple Silicon" || echo "Intel"))"

# Detect if running with sudo/as root
if [ "$EUID" -eq 0 ]; then
  IS_ROOT=true
  BIN_DIR="/usr/local/bin"
  CONFIG_DIR="/Library/Application Support/webappsgo/wthr"
  DATA_DIR="/Library/Application Support/webappsgo/wthr/data"
  LOG_DIR="/Library/Logs/webappsgo/wthr"
else
  IS_ROOT=false
  BIN_DIR="$HOME/.local/bin"
  CONFIG_DIR="$HOME/Library/Application Support/webappsgo/wthr"
  DATA_DIR="$HOME/Library/Application Support/webappsgo/wthr/data"
  LOG_DIR="$HOME/Library/Logs/webappsgo/wthr"
fi

echo "Install mode: $([ "$IS_ROOT" = true ] && echo "System (requires sudo)" || echo "User")"

mkdir -p "$BIN_DIR"

# Download binary
echo "Downloading ${PROJECTNAME}-darwin-${ARCH}..."
DOWNLOAD_URL="https://github.com/${GITHUB_REPO}/releases/${RELEASE_VERSION}/download/${PROJECTNAME}-darwin-${ARCH}"

if command -v curl &>/dev/null; then
  curl -L -o "${BIN_DIR}/${PROJECTNAME}" "$DOWNLOAD_URL"
elif command -v wget &>/dev/null; then
  wget -O "${BIN_DIR}/${PROJECTNAME}" "$DOWNLOAD_URL"
else
  echo -e "${RED}Error: curl or wget required${NC}"
  exit 1
fi

chmod +x "${BIN_DIR}/${PROJECTNAME}"
echo -e "${GREEN}✓ Binary installed to ${BIN_DIR}/${PROJECTNAME}${NC}"

# The binary owns launchd configuration, privilege handling, and service startup.
"${BIN_DIR}/${PROJECTNAME}" --service --install

# Print summary
echo -e "\n${GREEN}════════════════════════════════════════${NC}"
echo -e "${GREEN}✅ Installation Complete!${NC}"
echo -e "${GREEN}════════════════════════════════════════${NC}"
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
