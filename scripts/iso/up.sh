#!/bin/sh
# Start the isolated three-service rig for one ticket.
# Usage: scripts/iso/up.sh [ticket] [port-base]
set -eu

TICKET="${1-${NOFX_ISO_TICKET-06}}"
PORT_BASE="${2:-${NOFX_ISO_PORT_BASE:-18880}}"
export NOFX_ISO_TICKET="$TICKET"
export NOFX_ISO_PORT_BASE="$PORT_BASE"
export NOFX_ISO_PROJECT="${NOFX_ISO_PROJECT:-nofx-iso-$TICKET}"
export NOFX_ISO_BUILD_SHA="$(git rev-parse HEAD)"
. "$(dirname "$0")/common.sh"
require_ticket
require_ports_free

TICKET_DIR="$ISO_DIR/$TICKET"
CERT_DIR="$TICKET_DIR/certs"
DATA_DIR="$TICKET_DIR/data"
HARNESS_DIR="$TICKET_DIR/harness"
EVIDENCE_DIR="$TICKET_DIR/evidence"
LOG_DIR="$TICKET_DIR/logs"
PEER_DATA_DIR="$TICKET_DIR/peer-data"
EXEC_DIR="$TICKET_DIR/execution"
mkdir -p "$DATA_DIR" "$HARNESS_DIR" "$PEER_DATA_DIR" "$EXEC_DIR" "$EVIDENCE_DIR" "$LOG_DIR"

"$ISO_ROOT/scripts/iso/certs.sh" "$TICKET"

umask 077
if [ ! -f "$TICKET_DIR/secrets.env" ]; then
	{
		echo "PG_PASSWORD=$(openssl rand -hex 16)"
		echo "JWT_SECRET=$(openssl rand -base64 48 | tr -d '\n')"
		echo "DATA_ENCRYPTION_KEY=$(openssl rand -base64 32 | tr -d '\n')"
		printf '%s\n' "RSA_PRIVATE_KEY='$(openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null | awk '{printf "%s\\n", $0}')'"
	} > "$TICKET_DIR/secrets.env"
	echo "iso: generated secrets in $TICKET_DIR/secrets.env (0600)"
fi
. "$TICKET_DIR/secrets.env"
export NOFX_ISO_PG_PASSWORD="$PG_PASSWORD"

DB_NAME="$NOFX_ISO_PG_DB"
if [ ! -f "$TICKET_DIR/backend.env" ]; then
	cat > "$TICKET_DIR/backend.env" <<EOF
JWT_SECRET=$JWT_SECRET
DATA_ENCRYPTION_KEY=$DATA_ENCRYPTION_KEY
RSA_PRIVATE_KEY=$RSA_PRIVATE_KEY
DB_TYPE=postgres
DB_HOST=postgres
DB_PORT=5432
DB_USER=nofx
DB_PASSWORD=$PG_PASSWORD
DB_NAME=$DB_NAME
DB_SSLMODE=disable
GATE_API_BASE_PATH=http://fake:8090/api/v4
GATE_WS_URL=ws://fake:8090/v4/ws/usdt
NOFX_MARKET_DATA_BASE_PATH=http://fake:8090/api/v4
NOFX_HARNESS_URL=https://harness:8787
NOFX_HARNESS_SERVER_NAME=harness
EXPERIENCE_IMPROVEMENT=false
EOF
fi

if [ ! -f "$TICKET_DIR/backend-peer.env" ]; then
	sed "s/^DB_NAME=.*/DB_NAME=${DB_NAME}_peer/" "$TICKET_DIR/backend.env" > "$TICKET_DIR/backend-peer.env"
fi

if [ ! -f "$TICKET_DIR/harness.env" ]; then
	cat > "$TICKET_DIR/harness.env" <<EOF
HARNESS_LISTEN_ADDR=0.0.0.0:8787
HARNESS_DB_PATH=/data/harness.db
HARNESS_CERT_FILE=/certs/harness.crt
HARNESS_KEY_FILE=/certs/harness.key
HARNESS_CA_FILE=/certs/ca.crt
HARNESS_SERVER_NAME=nofx
HARNESS_BACKEND_URL=https://nofx:8788
HARNESS_MAX_STEP_ATTEMPTS=2
HARNESS_ISO_TRADER_API_KEY=sk-iso18
HARNESS_ISO_TRADER_BASE_URL=http://fake:8090/v1
HARNESS_ISO_TRADER_MODEL=iso18-model
HARNESS_ISO_TRADER_PROTOCOL=openai_chat_completions
HARNESS_ISO_ALLOW_PRIVATE_MODEL=1
EOF
fi

cat > "$TICKET_DIR/postgres-init.sql" <<EOF
CREATE DATABASE ${DB_NAME}_test;
CREATE DATABASE ${DB_NAME}_peer;
EOF

./scripts/deploy/build.sh
./scratch/deploy volume init --dir "$EXEC_DIR" \
	--volume-id "nofx-iso-$TICKET-execution" \
	--deployment "nofx-iso-$TICKET" --deployment "nofx-iso-$TICKET-peer"

echo "iso: building images (backend is a test build with fault hooks)"
compose build
compose up -d --remove-orphans

wait_healthy postgres 60
wait_healthy fake 60
compose exec -T postgres createdb -U "${NOFX_ISO_PG_USER:-nofx}" "${DB_NAME}_test" 2>/dev/null || true
compose exec -T postgres createdb -U "${NOFX_ISO_PG_USER:-nofx}" "${DB_NAME}_peer" 2>/dev/null || true
wait_healthy nofx 180
wait_healthy nofx-peer 180
wait_healthy harness 120
wait_healthy frontend 120

if [ -n "${NOFX_ISO_EMAIL:-}" ] && [ -n "${NOFX_ISO_PASSWORD:-}" ]; then
	code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT/api/register" \
		-H 'Content-Type: application/json' \
		-d "{\"email\":\"$NOFX_ISO_EMAIL\",\"password\":\"$NOFX_ISO_PASSWORD\",\"lang\":\"en\"}" || true)"
	case "$code" in
		200|201) echo "iso: seeded user $NOFX_ISO_EMAIL" ;;
		403) echo "iso: user table already initialized; skipped seed" ;;
		*) echo "iso: seed returned HTTP $code" >&2 ;;
	esac
fi

echo "iso: project $NOFX_ISO_PROJECT is up"
echo "iso: frontend  http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT"
echo "iso: backend   http://127.0.0.1:$NOFX_ISO_BACKEND_PORT (health) and https://127.0.0.1:$NOFX_ISO_BACKEND_TLS_PORT (mTLS)"
echo "iso: peer      http://127.0.0.1:$NOFX_ISO_PEER_BACKEND_PORT (health)"
echo "iso: harness   https://127.0.0.1:$NOFX_ISO_HARNESS_PORT (mTLS)"
echo "iso: fake      http://127.0.0.1:$NOFX_ISO_FAKE_PORT"
echo "iso: postgres  127.0.0.1:$NOFX_ISO_PG_PORT db=$DB_NAME test_db=${DB_NAME}_test"
echo "iso: execution $EXEC_DIR (shared lock volume copy for nofx and nofx-peer)"
record_ids "$EVIDENCE_DIR/up-ids.txt"
compose ps
