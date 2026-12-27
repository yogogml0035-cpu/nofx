#!/bin/sh
# Remove one isolated project's containers, network, volumes and built images
# one by one. Standing nofx-* resources are recorded and must be unchanged.
# Usage: scripts/iso/clean.sh [--purge]
set -eu
. "$(dirname "$0")/common.sh"
require_ticket

case "$PROJECT" in
	nofx-iso-*) ;;
	*) die "refusing to clean '$PROJECT': not an isolated project" ;;
esac

standing_ids() {
	docker ps --format '{{.ID}} {{.Names}} {{.Label "com.docker.compose.project"}}' \
		| awk '$2 ~ /^nofx-/ && $3 !~ /^nofx-iso-/ {print}'
}

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$EVIDENCE_DIR"
REPORT="$EVIDENCE_DIR/clean-$STAMP.txt"
BEFORE="$(standing_ids)"

for cid in $(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT"); do
	echo "iso: removing container $cid"
	docker rm -f "$cid" >/dev/null
done
for nid in $(docker network ls -q --filter "label=com.docker.compose.project=$PROJECT"); do
	echo "iso: removing network $nid"
	docker network rm "$nid" >/dev/null
done
for vid in $(docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT"); do
	echo "iso: removing volume $vid"
	docker volume rm "$vid" >/dev/null
done

compose down --volumes --remove-orphans >/dev/null 2>&1 || true

for image in $(compose config --images 2>/dev/null || true); do
	case "$image" in
		"$PROJECT"-*) echo "iso: removing image $image"; docker rmi "$image" >/dev/null 2>&1 || true ;;
	esac
done

LEFT="$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT")"
LEFT_NET="$(docker network ls -q --filter "label=com.docker.compose.project=$PROJECT")"
LEFT_VOL="$(docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT")"

AFTER="$(standing_ids)"
{
	echo "project=$PROJECT"
	echo "standing_before:"
	printf '%s\n' "$BEFORE"
	echo "standing_after:"
	printf '%s\n' "$AFTER"
	echo "left_containers=$LEFT"
	echo "left_networks=$LEFT_NET"
	echo "left_volumes=$LEFT_VOL"
} > "$REPORT"

if [ -n "$LEFT" ] || [ -n "$LEFT_NET" ] || [ -n "$LEFT_VOL" ]; then
	die "resources with project label remain: containers='$LEFT' networks='$LEFT_NET' volumes='$LEFT_VOL'"
fi
if [ "$BEFORE" != "$AFTER" ]; then
	die "standing nofx-* containers changed; see $REPORT"
fi

if [ "${1:-}" = "--purge" ]; then
	rm -rf "$DATA_DIR" "$PEER_DATA_DIR" "$HARNESS_DIR" "$LOG_DIR" "$CERT_DIR" "$EXEC_DIR"
	rm -f "$TICKET_DIR/backend.env" "$TICKET_DIR/backend-peer.env" "$TICKET_DIR/harness.env" "$TICKET_DIR/secrets.env" "$TICKET_DIR/postgres-init.sql" "$TICKET_DIR/token"
	echo "iso: purged data, certificates and generated env files from $TICKET_DIR"
fi

echo "iso: cleaned $PROJECT; report $REPORT"
