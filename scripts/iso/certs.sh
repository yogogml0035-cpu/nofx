#!/bin/sh
# Generate the rig's test CA and service certificates into scratch/iso/<ticket>/certs.
# Runtime mounts expose only backend/ and harness/; ca.key stays in CERT_DIR.
set -eu
TICKET_ARG="${1:-}"
case "$TICKET_ARG" in
	''|--force) ;;
	*) export NOFX_ISO_TICKET="$TICKET_ARG" ;;
esac
. "$(dirname "$0")/common.sh"
require_ticket
FORCE="${2:-}"
[ "$TICKET_ARG" = "--force" ] && FORCE="--force"

umask 077
mkdir -p "$CERT_DIR/backend" "$CERT_DIR/harness"

if [ -f "$CERT_DIR/backend/ca.crt" ] && [ -f "$CERT_DIR/backend/backend.crt" ] && [ -f "$CERT_DIR/backend/backend.key" ] \
	&& [ -f "$CERT_DIR/harness/ca.crt" ] && [ -f "$CERT_DIR/harness/harness.crt" ] && [ -f "$CERT_DIR/harness/harness.key" ] \
	&& [ "$FORCE" != "--force" ]; then
	echo "iso: reusing certificates in $CERT_DIR"
	exit 0
fi

set +x
cd "$CERT_DIR"
rm -f backend.crt backend.key harness.crt harness.key backend/* harness/*

openssl req -x509 -newkey rsa:2048 -nodes -keyout ca.key -out ca.crt -days 30 \
	-subj "/CN=nofx-iso-ca" >/dev/null 2>&1

openssl req -newkey rsa:2048 -nodes -keyout backend/backend.key -out backend.csr \
	-subj "/CN=backend" >/dev/null 2>&1
printf 'subjectAltName=DNS:backend,DNS:nofx\nextendedKeyUsage=serverAuth,clientAuth\n' > backend.ext
openssl x509 -req -CA ca.crt -CAkey ca.key -CAcreateserial -in backend.csr -out backend/backend.crt \
	-days 30 -sha256 -extfile backend.ext >/dev/null 2>&1

openssl req -newkey rsa:2048 -nodes -keyout harness/harness.key -out harness.csr \
	-subj "/CN=harness" >/dev/null 2>&1
printf 'subjectAltName=DNS:harness,DNS:nofx-harness\nextendedKeyUsage=serverAuth,clientAuth\n' > harness.ext
openssl x509 -req -CA ca.crt -CAkey ca.key -CAcreateserial -in harness.csr -out harness/harness.crt \
	-days 30 -sha256 -extfile harness.ext >/dev/null 2>&1

cp ca.crt backend/ca.crt
cp ca.crt harness/ca.crt
chmod 644 ca.crt backend/ca.crt backend/backend.crt harness/ca.crt harness/harness.crt
chmod 600 ca.key backend/backend.key harness/harness.key
rm -f backend.csr harness.csr backend.ext harness.ext ca.srl
echo "iso: certificates written to $CERT_DIR (backend/ and harness/)"
echo "iso: roles backend(CN=backend,SAN=backend,nofx) harness(CN=harness,SAN=harness,nofx-harness) ca(CN=nofx-iso-ca)"
echo "iso: private keys are 0600 and never printed; ca.key stays out of runtime subdirs"
