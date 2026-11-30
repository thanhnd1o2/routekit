#!/bin/sh
# Remove the RouteKit binary installed for the current user.
set -eu

DEST=${ROUTEKIT_INSTALL_DIR:-"$HOME/.local/bin"}
TARGET="$DEST/routekit"

if [ ! -e "$TARGET" ]; then
    echo "RouteKit is not installed at $TARGET"
    exit 0
fi

rm "$TARGET"
echo "Removed RouteKit from $TARGET"
echo "Profile configuration at ~/.config/routekit and runtime state are preserved."
