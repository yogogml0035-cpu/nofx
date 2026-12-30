#!/bin/sh
# Rebuild and recreate exactly one service, or the whole stack with "all".
# Usage: scripts/iso/replace.sh frontend|api|harness|all
set -eu
. "$(dirname "$0")/common.sh"
require_ticket

TARGET="${1:?usage: replace.sh frontend|api|harness|all}"
case "$TARGET" in
	frontend) SERVICE=frontend ;;
	api) SERVICE=nofx ;;
	harness) SERVICE=harness ;;
	all) SERVICE=all ;;
	*) die "unknown target '$TARGET' (frontend|api|harness|all)" ;;
esac

mkdir -p "$EVIDENCE_DIR"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
BEFORE="$EVIDENCE_DIR/replace-$TARGET-$STAMP-before.txt"
AFTER="$EVIDENCE_DIR/replace-$TARGET-$STAMP-after.txt"
record_ids "$BEFORE"

if [ "$SERVICE" = all ]; then
	compose build
	compose up -d --force-recreate --remove-orphans
	wait_healthy postgres 60
	wait_healthy fake 60
	wait_healthy nofx 180
	wait_healthy harness 120
	wait_healthy frontend 120
else
	compose build "$SERVICE"
	compose up -d --no-deps --force-recreate "$SERVICE"
	wait_healthy "$SERVICE" 180
fi

record_ids "$AFTER"
echo "iso: container IDs before"
cat "$BEFORE"
echo "iso: container IDs after"
cat "$AFTER"

if [ "$SERVICE" != all ]; then
	changed="$(ids_differ "$BEFORE" "$AFTER" | grep -v "^$SERVICE\$" || true)"
	if [ -n "$changed" ]; then
		die "unexpected container IDs changed: $changed"
	fi
	echo "iso: only $SERVICE was recreated"
fi
