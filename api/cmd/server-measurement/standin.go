package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Schiffer116/skipli/api/internal/awsfake"
	"github.com/Schiffer116/skipli/api/internal/workload"
)

// standIn serves DynamoDB and the user pool's keys over TLS, since encryption
// is part of what a DynamoDB call costs the API. The API finds DynamoDB by its
// endpoint setting, and the user pool, whose address is fixed, through a proxy.
type standIn struct {
	table       atomic.Pointer[awsfake.Table]
	workload    atomic.Pointer[workload.Workload]
	calls       atomic.Int64 // to DynamoDB since the last reset
	tokens      []string
	address     string
	proxy       string
	certificate string // file
	servers     []*http.Server
}

// startStandIn starts it with a token for each of as many users.
func startStandIn(users int) (*standIn, error) {
	signer, err := workload.NewSigner()
	if err != nil {
		return nil, err
	}
	s := &standIn{tokens: make([]string, users)}
	failures := make([]error, users)
	var signatures sync.WaitGroup
	for user := range users {
		signatures.Go(func() { s.tokens[user], failures[user] = signer.Token(user) })
	}
	signatures.Wait()
	if err := errors.Join(failures...); err != nil {
		return nil, err
	}

	issuer, err := url.Parse(workload.Issuer)
	if err != nil {
		return nil, err
	}
	certificate, err := s.createCertificate(issuer.Hostname())
	if err != nil {
		return nil, err
	}

	dynamoDB := awsfake.Handler(func(op string, body map[string]any) (int, any) {
		return s.table.Load().Respond(op, body)
	})
	keySet := signer.KeySet()
	encrypted, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.address = encrypted.Addr().String()
	s.serve(tls.NewListener(encrypted, &tls.Config{Certificates: []tls.Certificate{certificate}}),
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/.well-known/jwks.json") {
				w.Header().Set("Content-Type", "application/json")
				w.Write(keySet)
				return
			}
			// The time the stand-in itself needs is part of the delay.
			answerAt := time.Now().Add(s.workload.Load().DatabaseDelay(int(s.calls.Add(1))))
			dynamoDB.ServeHTTP(&delayedWriter{w, answerAt}, r)
		}))

	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.proxy = "http://" + proxy.Addr().String()
	s.serve(proxy, http.HandlerFunc(s.connect))
	return s, nil
}

// reset puts the boards back as they were, so every build reads the same ones.
func (s *standIn) reset(w *workload.Workload) {
	table := awsfake.NewTable()
	w.Seed(table)
	s.table.Store(table)
	s.workload.Store(w)
	s.calls.Store(0)
}

// delayedWriter begins its answer no earlier than at a given time.
type delayedWriter struct {
	http.ResponseWriter
	answerAt time.Time
}

func (w *delayedWriter) WriteHeader(status int) {
	time.Sleep(time.Until(w.answerAt))
	w.ResponseWriter.WriteHeader(status)
}

func (s *standIn) serve(listener net.Listener, handler http.Handler) {
	server := &http.Server{Handler: handler, ErrorLog: log.New(io.Discard, "", 0)}
	s.servers = append(s.servers, server)
	go server.Serve(listener)
}

func (s *standIn) close() {
	for _, server := range s.servers {
		server.Close()
	}
	os.Remove(s.certificate)
}

// connect answers a proxy's CONNECT with a connection to the stand-in itself,
// whatever address was asked for.
func (s *standIn) connect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
		return
	}
	target, err := net.Dial("tcp", s.address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer target.Close()
	client, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n")
	var copies sync.WaitGroup
	copies.Go(func() { io.Copy(target, client); target.Close() })
	copies.Go(func() { io.Copy(client, target); client.Close() })
	copies.Wait()
}

// createCertificate writes the certificate to a file for the API to trust.
func (s *standIn) createCertificate(host string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Skipli server measurement"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		DNSNames:              []string{host},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	file, err := os.CreateTemp("", "server-measurement-*.pem")
	if err != nil {
		return tls.Certificate{}, err
	}
	defer file.Close()
	s.certificate = file.Name()
	if err := pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
