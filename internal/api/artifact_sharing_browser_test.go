package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"testing"
)

// Exercise the board using canned replies, or a separately running loopback
// contract fixture. Neither mode sends a sign-in code or a real snapshot.
func TestArtifactSharingBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("set KAMACU_BROWSER_TEST=1 to run browser acceptance")
	}
	for _, mode := range []string{"default", "custom"} {
		t.Run(mode, func(t *testing.T) {
			origin := "https://kamacu.dev"
			if mode == "custom" {
				origin = testServer
			}
			mock := new(sharingFixture)
			var transport http.RoundTripper = mock
			var viewer, inbox string
			if raw := os.Getenv("KAMACU_TEST_SHARING_API"); raw != "" {
				loopback := func(raw, scheme string) *url.URL {
					t.Helper()
					u, err := url.Parse(raw)
					if err != nil || u.Scheme != scheme || u.User != nil || raw != scheme+"://"+u.Host {
						t.Fatal("expected a loopback test origin")
					}
					addr, err := netip.ParseAddrPort(u.Host)
					if err != nil || !addr.Addr().IsLoopback() {
						t.Fatal("expected a loopback test port")
					}
					return u
				}
				local := loopback(raw, "http")
				viewer = loopback(os.Getenv("KAMACU_TEST_SHARING_VIEWER"), "https").String()
				inbox = local.String() + "/_test/code"
				transport = sharingTransport(func(r *http.Request) (*http.Response, error) {
					req := r.Clone(r.Context())
					req.URL.Scheme, req.URL.Host = local.Scheme, local.Host
					req.Host = local.Host
					return http.DefaultTransport.RoundTrip(req)
				})
			} else {
				box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "12345678") }))
				defer box.Close()
				inbox = box.URL
			}
			srv, sharing := sharingServer(t, sharingTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme+"://"+r.URL.Host != origin {
					t.Error("wrong sharing destination")
					return nil, http.ErrNotSupported
				}
				if viewer == "" && mode == "custom" && r.Method == "DELETE" && r.URL.Path == "/v1/session" {
					return nil, http.ErrServerClosed
				}
				return transport.RoundTrip(r)
			}))
			startSharingWorker(t, sharing)
			cmd := exec.CommandContext(t.Context(), "node", "../../scripts/artifact-sharing-browser-check.cjs", srv.URL, viewer, inbox, mode)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("browser acceptance: %v\n%s", err, out)
			}
		})
	}
}
