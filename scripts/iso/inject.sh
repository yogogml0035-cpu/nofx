#!/bin/sh
# Trigger one rehearsal fault. E18 exits are delivered through the test-build
# backend; ticket 15 inserts the hook calls at the protection boundaries.
# Usage: scripts/iso/inject.sh e18-before-cancel|e18-after-cancel|e18-after-new|none
#        scripts/iso/inject.sh api-stop|api-start|harness-stop|harness-start|frontend-stop|frontend-start
#        scripts/iso/inject.sh upstream-delay <ms>|upstream-status <code> [times]|reset-upstream
set -eu
. "$(dirname "$0")/common.sh"
require_ticket

FAULT="${1:?usage: inject.sh <fault>}"
case "$FAULT" in
	e18-before-cancel) POINT=before_cancel ;;
	e18-after-cancel) POINT=after_cancel_before_new ;;
	e18-after-new) POINT=after_new_active ;;
	none) POINT="" ;;
	api-stop) compose stop nofx; echo "iso: api stopped"; exit 0 ;;
	api-start) compose start nofx; wait_healthy nofx 180; echo "iso: api started"; exit 0 ;;
	harness-stop) compose stop harness; echo "iso: harness stopped"; exit 0 ;;
	harness-start) compose start harness; wait_healthy harness 120; echo "iso: harness started"; exit 0 ;;
	frontend-stop) compose stop frontend; echo "iso: frontend stopped"; exit 0 ;;
	frontend-start) compose start frontend; wait_healthy frontend 120; echo "iso: frontend started"; exit 0 ;;
	upstream-delay)
		ms="${2:?usage: inject.sh upstream-delay <ms>}"
		code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/admin/delay" \
			-H 'Content-Type: application/json' -d "{\"ms\":$ms}")"
		echo "iso: fake upstream delay ${ms}ms (HTTP $code)"
		exit 0
		;;
	upstream-status)
		code_value="${2:?usage: inject.sh upstream-status <code> [times]}"
		times="${3:-1}"
		code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/admin/status" \
			-H 'Content-Type: application/json' -d "{\"code\":$code_value,\"times\":$times}")"
		echo "iso: fake upstream next $times request(s) return HTTP $code_value (HTTP $code)"
		exit 0
		;;
	reset-upstream)
		curl -s -o /dev/null -X POST "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/admin/reset"
		echo "iso: fake upstream counts reset"
		exit 0
		;;
	*) die "unknown fault '$FAULT'" ;;
esac

export NOFX_FAULT_INJECT="$POINT"
compose up -d --no-deps --force-recreate nofx
wait_healthy nofx 180
echo "iso: NOFX_FAULT_INJECT='$POINT' on backend $(container_id nofx)"
