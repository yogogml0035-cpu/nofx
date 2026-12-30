#!/bin/sh
# Export rig evidence as files: container IDs, harness tasks (the closest
# connection identity today), offline event sequence numbers, fake upstream
# counts and the recovery endpoint response.
set -eu
. "$(dirname "$0")/common.sh"
require_ticket

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
OUT="$EVIDENCE_DIR/capture-$STAMP"
mkdir -p "$OUT"

{
	echo '{"project":"'"$PROJECT"'","captured_at":"'"$STAMP"'","containers":['
	first=1
	for service in postgres fake nofx nofx-peer frontend harness; do
		cid="$(container_id "$service")"
		[ -n "$cid" ] || continue
		[ "$first" -eq 1 ] || echo ','
		first=0
		docker inspect -f '{"service":"'"$service"'","id":"{{.Id}}","name":"{{.Name}}","image":"{{.Config.Image}}","status":"{{.State.Status}}","health":"{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}","ports":{{json .NetworkSettings.Ports}},"networks":{{json .NetworkSettings.Networks}},"mounts":{{json .Mounts}}}' "$cid"
	done
	echo ']}'
} > "$OUT/containers.json"

if [ -f "$HARNESS_DIR/harness.db" ]; then
	tasks="$(sqlite3 -json "$HARNESS_DIR/harness.db" \
		"SELECT task_id, attempt, role, status, connection_id, upstream_accepts, rounds_used, tools_used, tokens_used, deadline_at, terminal_state, terminal_committed_at, created_at FROM tasks ORDER BY created_at" \
		2>/dev/null || true)"
	[ -n "$tasks" ] || tasks='[]'
	{
		echo '{"db":"harness/harness.db","note":"task 18 records durable task/connection identity, upstream accepts and terminal timing","tasks":'
		printf '%s\n' "$tasks"
		echo '}'
	} > "$OUT/connections.json"
	seqs="$(sqlite3 -json "$HARNESS_DIR/harness.db" \
		"SELECT task_id, attempt, seq, type, delivered, created_at, payload FROM events ORDER BY task_id, attempt, seq" \
		2>/dev/null || true)"
	[ -n "$seqs" ] || seqs='[]'
	printf '%s\n' "$seqs" > "$OUT/offline-seq.json"
else
	echo '{"db":"harness/harness.db","note":"harness store not created yet","tasks":[]}' > "$OUT/connections.json"
	echo '[]' > "$OUT/offline-seq.json"
fi

probe() {
	response="$(curl -s -w '\n%{http_code}' "$@")"
	code="$(printf '%s\n' "$response" | tail -n 1)"
	body="$(printf '%s\n' "$response" | sed '$d')"
	jq -n --arg body "$body" --arg code "$code" '{body:($body|try fromjson catch $body),http_code:($code|tonumber)}'
}
{
	echo '{"model_probe":'
	probe -X POST "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/v1/chat/completions" \
		-H 'Content-Type: application/json' -H 'X-NOFX-Probe: capture' \
		-d '{"model":"capture-probe","messages":[{"role":"user","content":"capture"}]}'
	echo ',"gate_probe":'
	probe "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/api/v4/futures/usdt/accounts" \
		-H 'KEY: iso-gate-key' -H 'X-NOFX-Probe: capture'
	echo '}'
} > "$OUT/probe.json"

curl -s "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/counts" > "$OUT/upstream-counts.json"
curl -s "http://127.0.0.1:$NOFX_ISO_FAKE_PORT/requests?limit=200" > "$OUT/upstream-requests.json"

if [ -n "${NOFX_ISO_TOKEN:-}" ]; then
	probe -H "Authorization: Bearer $NOFX_ISO_TOKEN" \
		"http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT/api/workspace/recovery" > "$OUT/recovery.json"
else
	echo '{"error":"NOFX_ISO_TOKEN not set; recovery endpoint not called"}' > "$OUT/recovery.json"
fi

compose logs --no-color > "$OUT/logs.txt" 2>&1 || true
if grep -E 'PRIVATE KEY|BEGIN [A-Z ]*PRIVATE' "$OUT/logs.txt" > "$OUT/secret-scan.txt"; then
	echo "iso: private key material found in captured logs" >&2
	cat "$OUT/secret-scan.txt" >&2
	exit 1
fi
echo "no private key markers" > "$OUT/secret-scan.txt"

for file in containers.json connections.json offline-seq.json upstream-counts.json upstream-requests.json probe.json recovery.json; do
	jq empty "$OUT/$file" || die "invalid JSON evidence: $file"
done

{
	echo "project=$PROJECT"
	echo "captured_at=$STAMP"
	echo "frontend=http://127.0.0.1:$NOFX_ISO_FRONTEND_PORT"
	echo "backend=http://127.0.0.1:$NOFX_ISO_BACKEND_PORT"
	echo "backend_mtls=https://127.0.0.1:$NOFX_ISO_BACKEND_TLS_PORT"
	echo "harness_mtls=https://127.0.0.1:$NOFX_ISO_HARNESS_PORT"
	echo "fake=http://127.0.0.1:$NOFX_ISO_FAKE_PORT"
	echo "postgres=127.0.0.1:$NOFX_ISO_PG_PORT"
	echo "upstream_total=$(sed -n 's/.*"total":\([0-9]*\).*/\1/p' "$OUT/upstream-counts.json" | head -1)"
	echo "containers:"
	for service in postgres fake nofx nofx-peer frontend harness; do
		echo "  $service $(container_id "$service") $(container_health "$service")"
	done
	echo "networks:"
	docker network ls --filter "name=$PROJECT" --format '{{.Name}}'
	echo "volumes:"
	docker volume ls --filter "name=$PROJECT" --format '{{.Name}}'
	echo "images:"
	compose config --images
} > "$OUT/summary.txt"

echo "iso: evidence written to $OUT"
cat "$OUT/summary.txt"
