package harness

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

type testCert struct {
	certPEM []byte
	keyPEM  []byte
	pool    *x509.CertPool
}

func TestMTLSListenerRequiresVerifiedClientCertificate(t *testing.T) {
	ca := newTestCA(t, "nofx-test-ca")
	server := ca.issue(t, "harness", []string{"harness"}, x509.ExtKeyUsageServerAuth)
	client := ca.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageClientAuth)

	serverTLS, err := (TLSConfig{CertPEM: server.certPEM, KeyPEM: server.keyPEM, CAPEM: ca.certPEM}).ServerTLSConfig()
	require.NoError(t, err)
	ln, err := NewListener("127.0.0.1:0", serverTLS)
	require.NoError(t, err)
	defer ln.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/identity", func(w http.ResponseWriter, r *http.Request) {
		id, err := IdentityFromRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(id)
	})
	go func() { _ = http.Serve(ln, mux) }()

	clientTLS, err := (TLSConfig{CertPEM: client.certPEM, KeyPEM: client.keyPEM, CAPEM: ca.certPEM, ServerName: "harness"}).ClientTLSConfig()
	require.NoError(t, err)
	resp, err := NewHTTPClient(clientTLS).Get("https://" + ln.Addr().String() + "/identity")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var id Identity
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&id))
	require.Equal(t, ServiceBackend, id.Service)

	_, err = NewHTTPClient(&tls.Config{RootCAs: ca.pool, ServerName: "harness", MinVersion: tls.VersionTLS12}).Get("https://" + ln.Addr().String() + "/identity")
	require.Error(t, err, "a client without a certificate must fail the mTLS handshake")

	otherCA := newTestCA(t, "nofx-other-ca")
	wrongClient := otherCA.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageClientAuth)
	wrongTLS, err := (TLSConfig{CertPEM: wrongClient.certPEM, KeyPEM: wrongClient.keyPEM, CAPEM: ca.certPEM, ServerName: "harness"}).ClientTLSConfig()
	require.NoError(t, err)
	_, err = NewHTTPClient(wrongTLS).Get("https://" + ln.Addr().String() + "/identity")
	require.Error(t, err, "a client certificate from another CA must fail verification")
}

func TestIdentityFromStateRejectsMissingPeer(t *testing.T) {
	_, err := IdentityFromState(tls.ConnectionState{})
	require.ErrorIs(t, err, ErrUnauthenticated)
}
