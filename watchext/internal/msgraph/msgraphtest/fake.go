// Package msgraphtest fakes the Microsoft sign-in and Graph for tests.
package msgraphtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/digiogithub/agentd/watchext/internal/msgraph"
)

// Account is the one signed in; UserID is its id.
const (
	Account = "ana@example.com"
	UserID  = "me-1"
)

// New serves Graph with h (paths without the version) and returns a
// credentials directory with Account signed in, and the server's Graph address.
func New(t *testing.T, h http.HandlerFunc) (dir, graph string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access" {
			w.WriteHeader(401)
			return
		}
		h(w, r)
	}))
	old := msgraph.Graph
	msgraph.Graph = srv.URL
	t.Cleanup(func() { srv.Close(); msgraph.Graph = old })
	dir = t.TempDir()
	b, _ := json.Marshal(msgraph.Credential{Account: Account, UserID: UserID, Client: "c", Tenant: "common", Refresh: "r", Access: "access", Expires: time.Now().Add(time.Hour)})
	if err := os.WriteFile(filepath.Join(dir, "microsoft-"+Account+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, srv.URL
}
