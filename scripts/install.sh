#!/usr/bin/env bash
# shellcheck shell=bash
# - - - - - - - - - - - - - - - - - - - - - - - -
##@Version           :  202612131324-git
# @@Author           :  Jason Hempstead
# @@Contact          :  git-admin@casjaysdev.pro
# @@License          :  MIT
# @@ReadME           :  {scriptname --help | README.md}
# @@Copyright        :  Copyright: (c) 2026 Jason Hempstead, Casjays Developments
# @@Created          :  Thursday, August 13, 2026 19:24 EDT
# @@File             :  install.sh
# @@Description      :  Generic OS/architecture-detecting installer for the wthr weather service binary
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
# wthr Weather Service Installer
# Detects OS and architecture, downloads the appropriate binary
set -eo pipefail

RELEASE_VERSION="${VERSION:-latest}"
VERSION="202612131324-git"
INSTALL_DIR="${INSTALL_DIR:-/usr/local/bin}"
REPO="webappsgo/wthr"
BINARY_NAME="wthr"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
# No Color
NC='\033[0m'

echo "🌤️  wthr Weather Service Installer"
echo ""

# Detect OS
OS="$(uname -s)"
case "${OS}" in
  Linux*) OS_TYPE=linux ;;
  Darwin*) OS_TYPE=darwin ;;
  CYGWIN*) OS_TYPE=windows ;;
  MINGW*) OS_TYPE=windows ;;
  *)
    echo -e "${RED}❌ Unsupported operating system: ${OS}${NC}"
    exit 1
    ;;
esac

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

echo -e "${GREEN}✓${NC} Detected: ${OS_TYPE}/${ARCH_TYPE}"

# Construct binary name
BINARY_FILE="${BINARY_NAME}-${OS_TYPE}-${ARCH_TYPE}"
if [ "${OS_TYPE}" = "windows" ]; then
  BINARY_FILE="${BINARY_FILE}.exe"
fi

# Get latest release version if not specified
if [ "${RELEASE_VERSION}" = "latest" ]; then
  echo "🔍 Fetching latest version..."
  RELEASE_VERSION=$(curl -s "https://api.github.com/repos/${REPO}/releases/latest" | grep -- '"tag_name":' | sed -E 's/.*"([^"]+)".*/\1/')
  if [ -z "${RELEASE_VERSION}" ]; then
    echo -e "${RED}❌ Failed to fetch latest version${NC}"
    exit 1
  fi
fi

echo -e "${GREEN}✓${NC} Version: ${RELEASE_VERSION}"

# Download URL
DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${RELEASE_VERSION}/${BINARY_FILE}"

echo "📥 Downloading from: ${DOWNLOAD_URL}"

# Create temp directory
TMP_DIR=$(mktemp -d)
__cleanup() {
  if [ -d "$TMP_DIR" ]; then
    rm -r -- "$TMP_DIR"
  fi
}
trap __cleanup EXIT

# Download binary
if ! curl -L -o "${TMP_DIR}/${BINARY_FILE}" "${DOWNLOAD_URL}"; then
  echo -e "${RED}❌ Download failed${NC}"
  exit 1
fi

echo -e "${GREEN}✓${NC} Downloaded successfully"

# Make executable
chmod +x "${TMP_DIR}/${BINARY_FILE}"

# Install
echo "📦 Installing to ${INSTALL_DIR}..."

if [ ! -w "${INSTALL_DIR}" ]; then
  echo -e "${YELLOW}⚠️  ${INSTALL_DIR} is not writable, using sudo${NC}"
  sudo mv "${TMP_DIR}/${BINARY_FILE}" "${INSTALL_DIR}/${BINARY_NAME}"
else
  mv "${TMP_DIR}/${BINARY_FILE}" "${INSTALL_DIR}/${BINARY_NAME}"
fi

echo -e "${GREEN}✅ Installation complete!${NC}"
echo ""
echo "Run: ${BINARY_NAME}"
echo "Or:  ${BINARY_NAME} --help"

# ex: ts=2 sw=2 et filetype=sh
