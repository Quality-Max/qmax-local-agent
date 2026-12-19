#!/bin/bash
# QualityMax Local Agent Installer for macOS/Linux
# Downloads the latest release from GitHub

set -e

REPO="Quality-Max/qmax-local-agent"

echo "QualityMax Local Agent Installer"
echo "================================"
echo ""

# Detect OS and architecture
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$ARCH" in
    x86_64)  ARCH="amd64" ;;
    aarch64) ARCH="arm64" ;;
    arm64)   ARCH="arm64" ;;
    *)
        echo "Error: Unsupported architecture: $ARCH"
        exit 1
        ;;
esac

case "$OS" in
    darwin|linux) ;;
    *)
        echo "Error: Unsupported OS: $OS"
        echo "For Windows, download the binary manually from:"
        echo "  https://github.com/$REPO/releases/latest"
        exit 1
        ;;
esac

BINARY_NAME="qmax-${OS}-${ARCH}"
echo "Detected: ${OS}/${ARCH}"

INSTALL_DIR="${HOME}/.qmax"
mkdir -p "$INSTALL_DIR"
chmod 700 "$INSTALL_DIR"
BASE="https://github.com/$REPO/releases"
if [ -n "${QMAX_VERSION:-}" ]; then
    BASE="$BASE/download/$QMAX_VERSION"
else
    BASE="$BASE/latest/download"
fi

download() {
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$BASE/$1" -o "$2"
    else
        wget -qO "$2" "$BASE/$1"
    fi
}

tmp=$(mktemp -d "$INSTALL_DIR/.install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
download SHA256SUMS "$tmp/SHA256SUMS"
download "$BINARY_NAME" "$tmp/qmax"
expected=$(awk -v file="$BINARY_NAME" '$2 == file { print $1 }' "$tmp/SHA256SUMS")
if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "$tmp/qmax")
else
    actual=$(shasum -a 256 "$tmp/qmax")
fi
if [[ ! "$expected" =~ ^[a-f0-9]{64}$ || "${actual%% *}" != "$expected" ]]; then
    echo "Checksum verification failed for $BINARY_NAME" >&2
    exit 1
fi
chmod 755 "$tmp/qmax"
mv -f "$tmp/qmax" "$INSTALL_DIR/qmax"
echo "Binary installed to: $INSTALL_DIR/qmax"

# Create symlink in /usr/local/bin (requires sudo)
if [ -w /usr/local/bin ]; then
    ln -sf "$INSTALL_DIR/qmax" /usr/local/bin/qmax
    echo "Created symlink: /usr/local/bin/qmax"
else
    echo ""
    echo "To make 'qmax' available globally, run:"
    echo "   sudo ln -sf $INSTALL_DIR/qmax /usr/local/bin/qmax"
fi

echo ""
echo "Installation complete!"
echo ""
echo "Quick start:"
echo "  qmax login                          # Authenticate via browser"
echo "  qmax projects                       # List your projects"
echo "  qmax run --cloud-url https://app.qualitymax.io  # Start the agent daemon"
echo ""
echo "Run 'qmax help' for all commands."
echo ""
