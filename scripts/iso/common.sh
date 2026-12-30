#!/bin/sh
# Shared helpers for the isolated rehearsal rig. Source this file; do not run it.

ISO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
COMPOSE_FILE="$ISO_ROOT/docker-compose.isolated.yml"
ISO_DIR="$ISO_ROOT/scratch/iso"

TICKET="${NOFX_ISO_TICKET-06}"
PROJECT="nofx-iso-$TICKET"
REQUESTED_PROJECT="${NOFX_ISO_PROJECT:-}"
PORT_BASE="${NOFX_ISO_PORT_BASE:-18880}"

export NOFX_ISO_TICKET="$TICKET"
export NOFX_ISO_PROJECT="$PROJECT"
export NOFX_ISO_PORT_BASE="$PORT_BASE"
export NOFX_ISO_PG_DB="nofx_uhta_$TICKET"
export NOFX_ISO_FRONTEND_PORT="${NOFX_ISO_FRONTEND_PORT:-$((PORT_BASE + 8))}"
export NOFX_ISO_BACKEND_PORT="${NOFX_ISO_BACKEND_PORT:-$PORT_BASE}"
export NOFX_ISO_BACKEND_TLS_PORT="${NOFX_ISO_BACKEND_TLS_PORT:-$((PORT_BASE + 3))}"
export NOFX_ISO_HARNESS_PORT="${NOFX_ISO_HARNESS_PORT:-$((PORT_BASE + 4))}"
export NOFX_ISO_FAKE_PORT="${NOFX_ISO_FAKE_PORT:-$((PORT_BASE + 1))}"
export NOFX_ISO_PG_PORT="${NOFX_ISO_PG_PORT:-$((PORT_BASE + 2))}"
export NOFX_ISO_PEER_BACKEND_PORT="${NOFX_ISO_PEER_BACKEND_PORT:-$((PORT_BASE + 9))}"

TICKET_DIR="$ISO_DIR/$TICKET"
CERT_DIR="$TICKET_DIR/certs"
DATA_DIR="$TICKET_DIR/data"
HARNESS_DIR="$TICKET_DIR/harness"
PEER_DATA_DIR="$TICKET_DIR/peer-data"
EXEC_DIR="$TICKET_DIR/execution"
EVIDENCE_DIR="$TICKET_DIR/evidence"
LOG_DIR="$TICKET_DIR/logs"

compose() {
	docker compose -p "$PROJECT" -f "$COMPOSE_FILE" "$@"
}

die() {
	echo "iso: $*" >&2
	exit 1
}

require_ticket() {
	case "$TICKET" in
		''|*[!a-z0-9-]*) die "ticket must match [a-z0-9-]+, got '$TICKET'" ;;
	esac
	case "$REQUESTED_PROJECT" in
		""|"nofx-iso-$TICKET") ;;
		*) die "NOFX_ISO_PROJECT must stay nofx-iso-$TICKET, got '$REQUESTED_PROJECT'" ;;
	esac
	case "$PROJECT" in
		nofx-iso-*) ;;
		*) die "project must start with nofx-iso-, got '$PROJECT'" ;;
	esac
}

port_in_use() {
	lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1
}

project_exists() {
	[ -n "$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT")" ]
}

port_owner_is_project() {
	owners="$(docker ps -q --filter "publish=$1")"
	[ -n "$owners" ] || return 1
	for cid in $owners; do
		[ "$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$cid" 2>/dev/null)" = "$PROJECT" ] || return 1
	done
	return 0
}

require_ports_free() {
	for port in "$NOFX_ISO_FRONTEND_PORT" "$NOFX_ISO_BACKEND_PORT" \
		"$NOFX_ISO_BACKEND_TLS_PORT" "$NOFX_ISO_HARNESS_PORT" \
		"$NOFX_ISO_FAKE_PORT" "$NOFX_ISO_PG_PORT" "$NOFX_ISO_PEER_BACKEND_PORT"; do
		case "$port" in
			8888|1188|8787) die "port $port belongs to a standing stack" ;;
		esac
		port_in_use "$port" || continue
		if project_exists && port_owner_is_project "$port"; then
			continue
		fi
		die "port $port is already in use; choose another NOFX_ISO_PORT_BASE"
	done
	return 0
}

container_id() {
	compose ps -q "$1" 2>/dev/null | head -1
}

container_health() {
	cid="$(container_id "$1")"
	test -n "$cid" || { echo missing; return; }
	docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || echo unknown
}

wait_healthy() {
	service="$1"
	timeout="${2:-120}"
	i=0
	while [ "$i" -lt "$timeout" ]; do
		health="$(container_health "$service")"
		case "$health" in
			healthy) return 0 ;;
		esac
		i=$((i + 1))
		sleep 1
	done
	compose ps "$service" >&2 || true
	die "$service did not become healthy in ${timeout}s (last: $(container_health "$service"))"
}

record_ids() {
	out="$1"
	: > "$out"
	for service in postgres fake nofx nofx-peer frontend harness; do
		printf '%s %s\n' "$service" "$(container_id "$service")" >> "$out"
	done
}

ids_differ() {
	awk 'NR==FNR { before[$1]=$2; next } { if (before[$1] != $2) print $1 }' "$1" "$2"
}
