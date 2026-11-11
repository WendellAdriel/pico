package repository

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi" // #nosec G504 -- serves git http-backend to tests only.
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// apiRoute is one canned API response.
type apiRoute struct {
	status  int
	headers map[string]string
	body    string
}

// hostedServer poses as repository hosts: a TLS server for the given names, reached through a
// CONNECT proxy so Composer and Pico both request the real hostnames.
type hostedServer struct {
	CAFile string
	Proxy  string

	mu       sync.Mutex
	ports    map[string]string
	routes   map[string]apiRoute
	fallback map[string]http.Handler
}

// newHostedServer serves hosts, given as "name" for port 443 or "name:port"; the proxy refuses
// any other port.
func newHostedServer(t *testing.T, hosts ...string) *hostedServer {
	t.Helper()
	h := &hostedServer{ports: map[string]string{}, routes: map[string]apiRoute{}, fallback: map[string]http.Handler{}}
	var names []string
	for _, host := range hosts {
		name, port, found := strings.Cut(host, ":")
		if !found {
			port = "443"
		}
		h.ports[name] = port
		names = append(names, name)
	}
	cert, certPEM := selfSigned(t, names)
	h.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(h.CAFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(h.serve))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	target := server.Listener.Addr().String()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		if name, port, err := net.SplitHostPort(r.Host); err != nil || h.ports[name] != port {
			http.Error(w, "unknown host", http.StatusBadGateway)
			return
		}
		upstream, err := (&net.Dialer{}).DialContext(r.Context(), "tcp", target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() {
			_, _ = io.Copy(upstream, client)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}))
	t.Cleanup(proxy.Close)
	h.Proxy = proxy.URL
	return h
}

// Environ is environ with every proxy variable replaced by this server's proxy.
func (h *hostedServer) Environ(environ []string) []string {
	var out []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasSuffix(strings.ToLower(name), "_proxy") || strings.HasPrefix(name, "GIT_SSL") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "https_proxy="+h.Proxy, "HTTPS_PROXY="+h.Proxy, "GIT_SSL_CAINFO="+h.CAFile)
}

// JSON registers a response for host and request URI.
func (h *hostedServer) JSON(host, uri string, status int, body string, headers ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := apiRoute{status: status, body: body, headers: map[string]string{}}
	for i := 0; i+1 < len(headers); i += 2 {
		r.headers[headers[i]] = headers[i+1]
	}
	h.routes[host+uri] = r
}

// Handle serves every unregistered request to host with handler.
func (h *hostedServer) Handle(host string, handler http.Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fallback[host] = handler
}

func (h *hostedServer) serve(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	h.mu.Lock()
	rt, ok := h.routes[host+r.RequestURI]
	handler := h.fallback[host]
	h.mu.Unlock()
	if !ok {
		if handler != nil {
			handler.ServeHTTP(w, r)
			return
		}
		rt = apiRoute{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
	}
	w.Header().Set("Content-Type", "application/json")
	for k, v := range rt.headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(rt.status)
	_, _ = io.WriteString(w, rt.body)
}

// selfSigned makes a test CA and a leaf certificate it signs for hosts; it returns the leaf and the CA PEM.
func selfSigned(t *testing.T, hosts []string) (tls.Certificate, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "pico test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: hosts[0]},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     hosts,
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		t.Fatal(err)
	}
	return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
}

// fakeSSH writes a GIT_SSH_COMMAND that runs the remote git command in root, so ssh clone URLs
// such as git@host:owner/repo.git read root/owner/repo.git.
func fakeSSH(t *testing.T, root string) string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "ssh")
	content := "#!/bin/sh\nfor last; do :; done\ncd '" + root + "' && exec sh -c \"$last\"\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil { // #nosec G306 -- an executable test script.
		t.Fatal(err)
	}
	return script
}

// gitBackend serves the git repositories under root over smart HTTP.
func gitBackend(git, root string) http.Handler {
	return &cgi.Handler{Path: git, Args: []string{"http-backend"}, Stderr: io.Discard, Env: []string{
		"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
	}}
}

// apiContent is a contents API response for content, base64 wrapped at 60 columns as GitHub does.
func apiContent(content string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	var lines []string
	for len(encoded) > 60 {
		lines = append(lines, encoded[:60])
		encoded = encoded[60:]
	}
	lines = append(lines, encoded)
	return `{"encoding":"base64","content":` + jsonString(strings.Join(lines, "\n")+"\n") + `}`
}
