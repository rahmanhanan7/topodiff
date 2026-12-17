#!/usr/bin/env sh
set -eu

REPO="rahmanhanan7/topodiff"
VERSION="${TOPODIFF_VERSION:-latest}"
INSTALL_DIR="${TOPODIFF_INSTALL_DIR:-}"

if [ -z "${INSTALL_DIR}" ]; then
  if [ -w /usr/local/bin ]; then
    INSTALL_DIR="/usr/local/bin"
  else
    INSTALL_DIR="${HOME}/.local/bin"
    mkdir -p "${INSTALL_DIR}"
  fi
fi

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "${OS}" in
  linux|darwin) ;;
  *) echo "Unsupported OS: ${OS}" >&2; exit 1 ;;
esac

ARCH="$(uname -m)"
case "${ARCH}" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: ${ARCH}" >&2; exit 1 ;;
esac

if [ "${VERSION}" = "latest" ]; then
  VERSION="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
  if [ -z "${VERSION}" ]; then
    echo "Could not resolve latest release tag for ${REPO}." >&2
    exit 1
  fi
fi

VER_NO_V="${VERSION#v}"
ARCHIVE="topodiff_${VER_NO_V}_${OS}_${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

echo "Downloading topodiff ${VERSION} (${OS}/${ARCH})..."
curl -fsSL "${BASE_URL}/${ARCHIVE}" -o "${TMP_DIR}/${ARCHIVE}"
curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "${TMP_DIR}" && grep " ${ARCHIVE}\$" checksums.txt | sha256sum -c - >/dev/null)
elif command -v shasum >/dev/null 2>&1; then
  (cd "${TMP_DIR}" && grep " ${ARCHIVE}\$" checksums.txt | shasum -a 256 -c - >/dev/null)
fi

tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}" topodiff
install -m 0755 "${TMP_DIR}/topodiff" "${INSTALL_DIR}/topodiff"

echo "Installed topodiff to ${INSTALL_DIR}/topodiff"
case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "Note: add ${INSTALL_DIR} to your PATH." ;;
esac
