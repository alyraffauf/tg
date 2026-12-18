package atproto

import (
	"bytes"
	"testing"
	"time"

	"github.com/alyraffauf/tg/internal/logutil"
)

func TestRestrictedHTTPClientWithLoggerPreservesTransportHardening(t *testing.T) {
	var buf bytes.Buffer
	loggers, err := logutil.New(&buf, logutil.Config{Verbosity: 2})
	if err != nil {
		t.Fatal(err)
	}
	client := NewRestrictedHTTPClientWithLogger(5*time.Second, false, loggers.HTTP)
	transport := unwrapHTTPTransport(client.Transport)
	if transport == nil {
		t.Fatal("unwrapHTTPTransport() returned nil when LoggingTransport is enabled")
	}
	if transport.Proxy != nil {
		t.Fatal("restricted HTTP client kept proxy enabled")
	}
	if client.CheckRedirect == nil {
		t.Fatal("restricted HTTP client did not disable redirects")
	}
}
