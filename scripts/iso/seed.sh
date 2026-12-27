#!/bin/sh
# Create the rig's browser user (first user only) and write a login token to
# scratch/iso/<ticket>/token for capture.sh. Requires NOFX_ISO_EMAIL and
# NOFX_ISO_PASSWORD; neither is printed.
set -eu
. "$(dirname "$0")/common.sh"
require_ticket

EMAIL="${NOFX_ISO_EMAIL:?set NOFX_ISO_EMAIL}"
PASSWORD="${NOFX_ISO_PASSWORD:?set NOFX_ISO_PASSWORD}"

code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT/api/register" \
	-H 'Content-Type: application/json' \
	-d "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\",\"lang\":\"en\"}" || true)"
case "$code" in
	200|201) echo "iso: registered $EMAIL" ;;
	403) echo "iso: user table already initialized; logging in" ;;
	*) die "register returned HTTP $code" ;;
esac

umask 077
response="$(curl -s -X POST "http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT/api/login" \
	-H 'Content-Type: application/json' \
	-d "{\"email\":\"$EMAIL\",\"password\":\"$PASSWORD\"}")"
token="$(printf '%s' "$response" | jq -r '.token // empty')"
[ -n "$token" ] || die "login did not return a token"
printf '%s\n' "$token" > "$TICKET_DIR/token"
echo "iso: token written to $TICKET_DIR/token (0600)"
