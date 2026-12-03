package transport

import (
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cafile and capath trust a server the system does not, as Composer's getTlsDefaults does. disable-tls drops
// both, as Composer then leaves TLS to PHP's defaults, and warns.
func TestTLSSettingsChooseTheTrustedCertificates(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer server.Close()
	certDir := t.TempDir()
	cafile := filepath.Join(certDir, "server.pem")
	if err := os.WriteFile(cafile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		config   map[string]any
		trusted  bool
		failure  string
		disabled bool
	}{
		{name: "system roots", config: map[string]any{}},
		{name: "cafile", config: map[string]any{"cafile": cafile}, trusted: true},
		{name: "capath", config: map[string]any{"capath": certDir}, trusted: true},
		{name: "disable-tls", config: map[string]any{"cafile": cafile, "disable-tls": true}, disabled: true},
		{name: "missing capath", config: map[string]any{"capath": filepath.Join(certDir, "nope")}, failure: "The configured capath was not valid or could not be read."},
		{name: "invalid cafile", config: map[string]any{"cafile": filepath.Join(certDir, "nope.pem")}, failure: "The configured cafile was not valid or could not be read."},
	} {
		t.Run(test.name, func(t *testing.T) {
			settings, err := SettingsFrom(testConfig(t, test.config), func(string) (string, bool) { return "", false })
			if err != nil {
				t.Fatal(err)
			}
			settings.MaxJobs, settings.UserAgent = 1, UserAgent(UserAgentInfo{})
			io := &testIO{}
			d, err := New(settings, NewAuth(testConfig(t, nil), io, nil), io, NewProxies(func(string) string { return "" }))
			if test.failure != "" {
				if err == nil || err.Error() != test.failure {
					t.Fatalf("got %v, want %q", err, test.failure)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Get(t.Context(), server.URL+"/x", Options{})
			if (err == nil) != test.trusted {
				t.Fatalf("trusted %v, error %v", test.trusted, err)
			}
			if warned := strings.Contains(io.output(), "SSL/TLS protection disabled"); warned != test.disabled {
				t.Fatalf("warning shown %v:\n%s", warned, io.output())
			}
		})
	}
}

// COMPOSER_IPRESOLVE=4 or 6 connects over that IP version only, as CURLOPT_IPRESOLVE does.
func TestIPResolveKeepsToOneIPVersion(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp6", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback:", err)
	}
	_ = listener.Close()
	addrs, err := net.DefaultResolver.LookupHost(t.Context(), "localhost")
	if err != nil || len(addrs) < 2 {
		t.Skip("localhost does not resolve to both IPv4 and IPv6")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer server.Close()
	url := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	for value, reaches := range map[string]bool{"": true, "4": true, "6": false} {
		settings, err := SettingsFrom(testConfig(t, map[string]any{"secure-http": false}), func(name string) (string, bool) {
			if name != "COMPOSER_IPRESOLVE" {
				return "", false
			}
			return value, value != ""
		})
		if err != nil {
			t.Fatal(err)
		}
		f := newFixture(t, settings, nil, nil)
		if _, err := f.downloader.Get(t.Context(), url, Options{}); (err == nil) != reaches {
			t.Errorf("COMPOSER_IPRESOLVE=%q: reaches the IPv4 server %v, error %v", value, reaches, err)
		}
	}
}
