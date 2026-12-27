#!/bin/sh
# Generate the rig's test CA and service certificates into scratch/iso/<ticket>/certs.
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
mkdir -p "$CERT_DIR"

if [ -f "$CERT_DIR/ca.crt" ] && [ -f "$CERT_DIR/backend.crt" ] && [ -f "$CERT_DIR/harness.crt" ] && [ "$FORCE" != "--force" ]; then
	echo "iso: reusing certificates in $CERT_DIR"
	exit 0
fi

set +x
cd "$CERT_DIR"
openssl req -x509 -newkey rsa:2048 -nodes -keyout ca.key -out ca.crt -days 30 \
	-subj "/CN=nofx-iso-ca" >/dev/null 2>&1

openssl req -newkey rsa:2048 -nodes -keyout backend.key -out backend.csr \
	-subj "/CN=backend" >/dev/null 2>&1
printf 'subjectAltName=DNS:backend,DNS:nofx\nextendedKeyUsage=serverAuth,clientAuth\n' > backend.ext
openssl x509 -req -CA ca.crt -CAkey ca.key -CAcreateserial -in backend.csr -out backend.crt \
	-days 30 -sha256 -extfile backend.ext >/dev/null 2>&1

openssl req -newkey rsa:2048 -nodes -keyout harness.key -out harness.csr \
	-subj "/CN=harness" >/dev/null 2>&1
printf 'subjectAltName=DNS:harness\nextendedKeyUsage=serverAuth,clientAuth\n' > harness.ext
openssl x509 -req -CA ca.crt -CAkey ca.key -CAcreateserial -in harness.csr -out harness.crt \
	-days 30 -sha256 -extfile harness.ext >/dev/null 2>&1

chmod 644 ca.crt backend.crt harness.crt
chmod 600 ca.key backend.key harness.key
rm -f backend.csr harness.csr backend.ext harness.ext ca.srl
echo "iso: certificates written to $CERT_DIR"
echo "iso: roles backend(CN=backend,SAN=nofx) harness(CN=harness,SAN=harness) ca(CN=nofx-iso-ca)"
echo "iso: private keys are 0600 and never printed"
