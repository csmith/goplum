package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type FactValue = isFact_Value

// Connect creates a client for the API at address ("host:port"), using mutual
// TLS with the given client certificate, key and CA certificate.
func Connect(address, certPath, keyPath, caPath string) (*grpc.ClientConn, error) {
	certs, pool, err := LoadCertificates(certPath, keyPath, caPath)
	if err != nil {
		return nil, fmt.Errorf("unable to load certificates: %w", err)
	}

	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid address: %w", err)
	}

	return grpc.NewClient(
		address,
		grpc.WithTransportCredentials(
			credentials.NewTLS(
				&tls.Config{
					ServerName:   host,
					Certificates: certs,
					RootCAs:      pool,
					MinVersion:   tls.VersionTLS13,
				},
			),
		),
	)
}

// ConnectWithToken creates a client for the API at address ("host:port"),
// sending an OIDC access token from tokens with each call. The server's
// certificate is checked against the system's trusted roots, or against the
// CA certificate at caPath if it isn't empty.
func ConnectWithToken(address string, tokens oauth2.TokenSource, caPath string) (*grpc.ClientConn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid address: %w", err)
	}

	tlsConfig := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS13,
	}

	if caPath != "" {
		pool, err := LoadCertPool(caPath)
		if err != nil {
			return nil, err
		}
		tlsConfig.RootCAs = pool
	}

	return grpc.NewClient(
		address,
		grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)),
		grpc.WithPerRPCCredentials(tokenCredentials{tokens: tokens}),
	)
}

// tokenCredentials sends an access token as a bearer token in each call's metadata.
type tokenCredentials struct {
	tokens oauth2.TokenSource
}

func (c tokenCredentials) GetRequestMetadata(_ context.Context, _ ...string) (map[string]string, error) {
	token, err := c.tokens.Token()
	if err != nil {
		return nil, fmt.Errorf("unable to get access token: %w", err)
	}
	return map[string]string{"authorization": "Bearer " + token.AccessToken}, nil
}

func (c tokenCredentials) RequireTransportSecurity() bool {
	return true
}

func LoadCertificates(localCert, localKey, caCert string) ([]tls.Certificate, *x509.CertPool, error) {
	certificate, err := tls.LoadX509KeyPair(localCert, localKey)
	if err != nil {
		return nil, nil, err
	}

	certPool, err := LoadCertPool(caCert)
	if err != nil {
		return nil, nil, err
	}

	return []tls.Certificate{certificate}, certPool, nil
}

// LoadCertPool reads the PEM-encoded CA certificates at path.
func LoadCertPool(path string) (*x509.CertPool, error) {
	bs, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read ca cert: %v", err)
	}

	certPool := x509.NewCertPool()
	if !certPool.AppendCertsFromPEM(bs) {
		return nil, errors.New("failed to append ca cert")
	}

	return certPool, nil
}
