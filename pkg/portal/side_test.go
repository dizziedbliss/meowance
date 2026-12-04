package portal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestUnreachableSaysWhoseSide(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer up.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer sick.Close()
	tlsUp := httptest.NewTLSServer(http.NotFoundHandler()) // like the real portal: the proxy has to CONNECT
	defer tlsUp.Close()
	deadProxy := down.Listener.Addr().String()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusProxyAuthRequired) }))
	defer refusing.Close()

	for _, tc := range []struct {
		name, portal, proxy string
		want                error
	}{
		{"proxy dead, portal answers", up.URL, deadProxy, ErrOurSide},
		{"proxy refuses us", tlsUp.URL, refusing.Listener.Addr().String(), ErrOurSide},
		{"proxy dead, portal dead too", down.URL, deadProxy, ErrPortalDown},
		{"proxy dead, portal erroring", sick.URL, deadProxy, ErrPortalDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{BaseURL: tc.portal, Timeout: 2 * time.Second}
			c.useProxy(newProxySession("u", "secret", tc.proxy))
			if tc.portal == tlsUp.URL {
				c.direct = tlsUp.Client().Transport // trusts the test certificate
			}
			_, err := c.Fetch(context.Background(), "4MC00AA000", time.Date(2004, 8, 15, 0, 0, 0, 0, time.UTC), Extras{})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
