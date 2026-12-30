package harness

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
)

// TLSConfig is the mTLS material surface. Files are used in deployments; PEM
// fields are used by in-process tests and avoid writing private keys to disk.
type TLSConfig struct {
	CertFile   string
	KeyFile    string
	CAFile     string
	ServerName string
	CertPEM    []byte
	KeyPEM     []byte
	CAPEM      []byte
}

// ServerTLSConfig requires and verifies a client certificate.
func (c TLSConfig) ServerTLSConfig() (*tls.Config, error) {
	cert, err := c.keyPair()
	if err != nil {
		return nil, err
	}
	pool, err := c.caPool()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		MinVersion:   tls.VersionTLS12,
	}, nil
}

// ClientTLSConfig presents the service certificate and verifies the server.
func (c TLSConfig) ClientTLSConfig() (*tls.Config, error) {
	cert, err := c.keyPair()
	if err != nil {
		return nil, err
	}
	pool, err := c.caPool()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   c.ServerName,
		MinVersion:   tls.VersionTLS12,
	}, nil
}

func (c TLSConfig) keyPair() (tls.Certificate, error) {
	if len(c.CertPEM) > 0 && len(c.KeyPEM) > 0 {
		return tls.X509KeyPair(c.CertPEM, c.KeyPEM)
	}
	if c.CertFile != "" && c.KeyFile != "" {
		return tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	}
	return tls.Certificate{}, errors.New("harness: TLS certificate and key are required")
}

func (c TLSConfig) caPool() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if len(c.CAPEM) > 0 {
		if !pool.AppendCertsFromPEM(c.CAPEM) {
			return nil, errors.New("harness: failed to parse CA PEM")
		}
		return pool, nil
	}
	if c.CAFile == "" {
		return nil, errors.New("harness: TLS CA is required")
	}
	data, err := os.ReadFile(c.CAFile)
	if err != nil {
		return nil, err
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("harness: failed to parse CA file")
	}
	return pool, nil
}

// NewListener opens a mutual-TLS listener.
func NewListener(addr string, cfg *tls.Config) (net.Listener, error) {
	if cfg == nil {
		return nil, errors.New("harness: TLS config is required")
	}
	return tls.Listen("tcp", addr, cfg)
}

// NewHTTPClient builds a client whose transport uses the mTLS config.
func NewHTTPClient(cfg *tls.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
}

// IdentityFromState extracts the peer service role from a verified certificate.
func IdentityFromState(cs tls.ConnectionState) (Identity, error) {
	if len(cs.PeerCertificates) == 0 {
		return Identity{}, ErrUnauthenticated
	}
	cert := cs.PeerCertificates[0]
	service := ServiceRole(cert.Subject.CommonName)
	if service == "" && len(cert.DNSNames) > 0 {
		service = ServiceRole(cert.DNSNames[0])
	}
	if service == "" {
		return Identity{}, ErrUnauthenticated
	}
	return Identity{Service: service, Subject: cert.Subject.CommonName, Serial: cert.SerialNumber.String()}, nil
}

// IdentityFromRequest extracts the mTLS peer identity from a request.
func IdentityFromRequest(r *http.Request) (Identity, error) {
	if r == nil || r.TLS == nil {
		return Identity{}, ErrUnauthenticated
	}
	return IdentityFromState(*r.TLS)
}

// RequirePeerRole extracts the peer identity and checks its service role.
func RequirePeerRole(r *http.Request, role ServiceRole) (Identity, error) {
	id, err := IdentityFromRequest(r)
	if err != nil {
		return id, err
	}
	if id.Service != role {
		return id, &ProtocolError{
			Code:        "UNAUTHORIZED_PEER",
			Message:     fmt.Sprintf("harness: peer %q is not %q", id.Service, role),
			Recoverable: true,
			Err:         ErrUnauthenticated,
		}
	}
	return id, nil
}
