package replicate

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// ErrUnknownMachine means the other side's key is not a Machine of any
// Project this Machine holds.
var ErrUnknownMachine = errors.New("not a machine of any project here")

type certResult struct {
	cert tls.Certificate
	err  error
}

// certificate returns this Machine's self-signed certificate. Nothing about
// it but the key matters: the other side checks the key against its Project
// logs, and the handshake proves this side holds the private half.
func (n *Node) certificate() (tls.Certificate, error) {
	n.certOnce.Do(func() {
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
		if err != nil {
			n.cert.err = err
			return
		}
		tmpl := &x509.Certificate{
			SerialNumber: serial,
			Subject:      pkix.Name{CommonName: "kith machine"},
			NotBefore:    time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
			NotAfter:     time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, n.self(), n.Key)
		n.cert = certResult{cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: n.Key}, err: err}
	})
	return n.cert.cert, n.cert.err
}

// tlsConfig is the mTLS setup for either side. trust judges the key the
// other side proves; nil trusts any key, as the server does: it lets every
// Machine through the handshake and then shuts every endpoint but join to
// keys that are no Machine of a Project held here.
func (n *Node) tlsConfig(server bool, trust func(ed25519.PublicKey) error) (*tls.Config, error) {
	cert, err := n.certificate()
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{ALPN},
		// The chain is checked below against the Project logs, not CAs.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			key, err := certKey(raw)
			if err != nil || trust == nil {
				return err
			}
			return trust(key)
		},
	}
	if server {
		cfg.ClientAuth = tls.RequireAnyClientCert
	}
	return cfg, nil
}

// trustMachine trusts the Machines of the Projects held here, or only want
// when it is set.
func (n *Node) trustMachine(want ed25519.PublicKey) func(ed25519.PublicKey) error {
	return func(key ed25519.PublicKey) error {
		if want != nil && !key.Equal(want) {
			return fmt.Errorf("expected %s, reached %s", describe(want), describe(key))
		}
		v, err := n.view()
		if err != nil {
			return err
		}
		if !v.knows(key) {
			return fmt.Errorf("%s: %w", describe(key), ErrUnknownMachine)
		}
		return nil
	}
}

// certKey returns the Ed25519 key of the one certificate the other side
// sent.
func certKey(raw [][]byte) (ed25519.PublicKey, error) {
	if len(raw) != 1 {
		return nil, fmt.Errorf("want one self-signed certificate, got %d", len(raw))
	}
	cert, err := x509.ParseCertificate(raw[0])
	if err != nil {
		return nil, err
	}
	key, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("certificate key is not Ed25519")
	}
	return key, nil
}

// otherKey returns the key the other side proved in a finished handshake.
func otherKey(st tls.ConnectionState) (ed25519.PublicKey, error) {
	if st.NegotiatedProtocol != ALPN {
		return nil, fmt.Errorf("the other side does not speak %s", ALPN)
	}
	if len(st.PeerCertificates) != 1 {
		return nil, errors.New("no certificate from the other side")
	}
	key, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("certificate key is not Ed25519")
	}
	return key, nil
}
