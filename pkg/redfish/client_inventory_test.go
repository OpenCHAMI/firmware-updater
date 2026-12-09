package redfish

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiscoverTargetsFromInventoryMemberErrors(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		status  int
		timeout bool
	}{
		{name: "missing member", status: http.StatusNotFound},
		{name: "unavailable member", status: http.StatusServiceUnavailable},
		{name: "member timeout", timeout: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/redfish/v1/UpdateService/FirmwareInventory":
					_, _ = fmt.Fprint(w, `{"Members":[{"@odata.id":"/unreadable"},{"@odata.id":"/BMC"}]}`)
				case "/unreadable":
					if scenario.timeout {
						<-r.Context().Done()
						return
					}
					w.WriteHeader(scenario.status)
				case "/BMC":
					_, _ = fmt.Fprint(w, `{"Id":"BMC"}`)
				}
			}))
			defer server.Close()
			client := NewClientWithOptions(strings.TrimPrefix(server.URL, "https://"), "u", "p", ClientOptions{Timeout: 100 * time.Millisecond})
			targets, err := client.DiscoverTargetsFromInventory(context.Background(), "BMC")
			if scenario.status == http.StatusNotFound {
				if err != nil || len(targets) != 1 || targets[0] != "/BMC" {
					t.Fatalf("expected 404 fallback, got %v, %v", targets, err)
				}
			} else if err == nil || len(targets) != 0 || !strings.Contains(err.Error(), "issue communicating with node") {
				t.Fatalf("expected communication failure, got %v, %v", targets, err)
			}
		})
	}
}
