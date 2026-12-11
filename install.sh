#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
INSTALL_DIR="${SHIP_INSTALL_DIR:-$HOME/.local/bin}"

mkdir -p "$INSTALL_DIR"

echo "Building ship..."
(
  cd "$REPO_DIR"
  go build -trimpath -ldflags="-s -w" -o "$INSTALL_DIR/ship" ./cmd/ship
)

echo "Installed: $INSTALL_DIR/ship"
"$INSTALL_DIR/ship" install-skill
"$INSTALL_DIR/ship" version
