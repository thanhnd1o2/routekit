#!/bin/sh
# Install RouteKit for the current user without changing system directories.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
DEST=${ROUTEKIT_INSTALL_DIR:-"$HOME/.local/bin"}
TARGET="$DEST/routekit"

if [ -x "$ROOT/routekit" ]; then
    BINARY="$ROOT/routekit"
else
    if ! command -v go >/dev/null 2>&1; then
        echo "error: Go is required to build RouteKit. Run 'make build' first or install Go." >&2
        exit 1
    fi
    echo "Building RouteKit..."
    (cd "$ROOT" && go build -o routekit ./cmd/routekit)
    BINARY="$ROOT/routekit"
fi

mkdir -p "$DEST"
install -m 0755 "$BINARY" "$TARGET"

echo "Installed RouteKit to $TARGET"
case ":$PATH:" in
    *":$DEST:"*) ;;
    *)
        echo "Add $DEST to your PATH to run 'routekit' from any directory."
        ;;
esac
