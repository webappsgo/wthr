#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612160807-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  linux.sh
# @@Description      :  Linux installer for the wthr weather service using built-in service support
# @@Changelog        :  Bring script into CasjaysDev header and lint compliance
# @@TODO             :  none
# @@Other            :  none
# @@Resource         :  none
# @@Terminal App     :  yes
# @@sudo/root        :  yes
# @@Template         :  shell/bash
# - - - - - - - - - - - - - - - - - - - - - - - -
# shellcheck disable=SC1001,SC1003,SC2001,SC2003,SC2016,SC2031,SC2090,SC2115,SC2120,SC2155,SC2199,SC2229,SC2317,SC2329
# - - - - - - - - - - - - - - - - - - - - - - - -
# wthr Weather Service - Linux Installer with built-in service support
set -eo pipefail

RELEASE_VERSION="${WTHR_VERSION:-${VERSION:-latest}}"
VERSION="202612160807-git"
: "$VERSION"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"
REPO="webappsgo/wthr"
BINARY_NAME="wthr"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
NC='\033[0m'

echo "🌤️  wthr Weather Service - Linux Installer"
echo ""

# Check if running as root
if [ "$EUID" -ne 0 ]; then
  echo -e "${RED}❌ This script must be run as root${NC}"
  echo "Please run: sudo $0"
  exit 1
fi

# Detect architecture
ARCH="$(uname -m)"
case "${ARCH}" in
  x86_64) ARCH_TYPE=amd64 ;;
  amd64) ARCH_TYPE=amd64 ;;
  arm64) ARCH_TYPE=arm64 ;;
  aarch64) ARCH_TYPE=arm64 ;;
  *)
    echo -e "${RED}❌ Unsupported architecture: ${ARCH}${NC}"
    exit 1
    ;;
esac

echo -e "${GREEN}✓${NC} Detected: linux/${ARCH_TYPE}"

# Get latest version
if [ "${RELEASE_VERSION}" = "latest" ]; then
  echo "🔍 Fetching latest version..."
  RELEASE_VERSION=$(curl -s "https://api.github.com/repos/${REPO}/releases/latest" | grep -- '"tag_name":' | sed -E 's/.*"([^"]+)".*/\1/')
fi

BINARY_FILE="${BINARY_NAME}-linux-${ARCH_TYPE}"
DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${RELEASE_VERSION}/${BINARY_FILE}"

echo "📥 Downloading ${RELEASE_VERSION}..."
TMP_DIR=$(mktemp -d)
__cleanup() {
  if [ -d "$TMP_DIR" ]; then
    rm -r -- "$TMP_DIR"
  fi
}
trap __cleanup EXIT

curl -L -o "${TMP_DIR}/${BINARY_FILE}" "${DOWNLOAD_URL}"
chmod +x "${TMP_DIR}/${BINARY_FILE}"

# Install binary
echo "📦 Installing binary..."
mv "${TMP_DIR}/${BINARY_FILE}" "${INSTALL_DIR}/${BINARY_NAME}"

# The binary owns systemd configuration, service-account setup, and startup.
"${INSTALL_DIR}/${BINARY_NAME}" --service --install

# ex: ts=2 sw=2 et filetype=sh
