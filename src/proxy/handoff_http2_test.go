package proxy

import (
	"crypto/tls"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"
)

// HTTP/2 for the web UI, on a server whose TLSConfig says nothing about ALPN
// before StartHTTPHandoff — which is how startHTTPSServer builds it.

func h2TestServer(t *testing.T) *http.Server {
	t.Helper()
	cert := testCertificate(t)
	return &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(r.Proto)) }),
		IdleTimeout:       30 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }},
	}
}

// startTLSTestServer serves srv on a socket of its own, after whatever Serve is
// already running, so the plain handoff listener is the one that gets there first
func startTLSTestServer(t *testing.T, srv *http.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && err != http.ErrServerClosed {
			t.Log(err)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	return ln.Addr().String()
}

// An http.Server serves ALPN "h2" only once it has an HTTP/2 server, and the
// first Serve or ServeTLS call settles that once and for all: ServeTLS always
// creates one, plain Serve only when TLSConfig already advertises "h2".
// StartHTTPHandoff runs a plain Serve next to the TLS server, so it has to
// promise HTTP/2 first — otherwise a plain handoff Serve that gets there first
// decides for the whole server, and its socket then accepts every client that
// negotiated h2 and closes the connection without an answer, HTTP/1.1 unaffected.
func TestHandoff_PlainServeFirstKeepsHTTP2(t *testing.T) {
	srv := h2TestServer(t)
	StartHTTPHandoff(srv, true)
	t.Cleanup(func() { currentHTTPHandoff.Store(nil); srv.Close() })
	if !slices.Contains(srv.TLSConfig.NextProtos, "h2") {
		t.Fatal(`StartHTTPHandoff left TLSConfig.NextProtos without "h2"`)
	}

	addr := startTLSTestServer(t, srv)

	// the symptom: the h2 socket answers instead of closing the connection
	req, err := http.NewRequest("GET", "https://"+addr+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http2.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: "vault.example.com"}}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("HTTP/2 request: %v", err)
	}
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("answered over %s, want HTTP/2", resp.Proto)
	}

	// HTTP/1.1 on the same server: the fix must not trade one for the other
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		InsecureSkipVerify: true, ServerName: "vault.example.com", NextProtos: []string{"http/1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: vault.example.com\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("HTTP/1.1 request: %v", err)
	}
	if !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 200") {
		t.Fatalf("HTTP/1.1 answered %q", string(buf[:n]))
	}
}

// An HTTP-only server has no TLSConfig of its own; startHTTP2 still needs
// somewhere to make the promise.
func TestHandoff_StartHTTP2WithoutTLSConfig(t *testing.T) {
	srv := &http.Server{Handler: http.NotFoundHandler()}
	startHTTP2(srv)
	if srv.TLSConfig == nil || !slices.Contains(srv.TLSConfig.NextProtos, "h2") {
		t.Fatalf("startHTTP2 left TLSConfig = %+v", srv.TLSConfig)
	}
}

// startHTTP2 runs on every RestartHTTPServer, and must not grow a NextProtos
// slice that already advertises "h2".
func TestHandoff_StartHTTP2IsIdempotent(t *testing.T) {
	srv := h2TestServer(t)
	startHTTP2(srv)
	before := len(srv.TLSConfig.NextProtos)
	startHTTP2(srv)
	startHTTP2(srv)
	if len(srv.TLSConfig.NextProtos) != before {
		t.Fatalf("NextProtos grew to %v", srv.TLSConfig.NextProtos)
	}
}
