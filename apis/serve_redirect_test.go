package apis

import (
	"bytes"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

func TestServeHTTPRedirectReportsTheListenerError(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)

	serveHTTPRedirect(core.NewBaseApp(core.BaseAppConfig{}), taken.Addr().String(), http.NotFoundHandler())

	if !strings.Contains(out.String(), "redirect") {
		t.Fatalf("expected the listener error to be reported, got %q", out.String())
	}
}
