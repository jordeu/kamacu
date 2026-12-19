package api

import (
	"net/http"
	"testing"
)

func TestNotificationMuteSettings(t *testing.T) {
	srv, db, _ := newTestServer(t)
	projectID := createProject(t, srv, gitRepo(t))
	projectPath := "/api/projects/" + itoa(projectID)
	if _, err := db.Exec(`UPDATE projects SET github_repo='Acme/Repo' WHERE id=?`, projectID); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []struct {
		list, path string
	}{
		{"/api/projects", projectPath},
		{"/api/workspaces", "/api/workspaces/1"},
	} {
		t.Run(scope.list, func(t *testing.T) {
			url := srv.URL + scope.path
			check := func(muted bool) {
				t.Helper()
				status, list := doJSONList(t, srv.URL+scope.list)
				if status != http.StatusOK || len(list) != 1 || list[0]["notifications_muted"] != muted {
					t.Fatalf("want muted=%t, got %d %v", muted, status, list)
				}
				var active bool
				if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM notification_mute_periods WHERE repository='acme/repo' AND ended_at IS NULL)`).Scan(&active); err != nil || active != muted {
					t.Fatalf("active mute=%v, err=%v", active, err)
				}
			}
			check(false)
			for _, muted := range []bool{true, false} {
				status, body := doJSON(t, "PATCH", url, map[string]any{"notifications_muted": muted})
				if status != http.StatusOK || body["notifications_muted"] != muted {
					t.Fatalf("mute=%v: %d %v", muted, status, body)
				}
				status, body = doJSON(t, "PATCH", url, map[string]any{"name": "Renamed"})
				if status != http.StatusOK || body["notifications_muted"] != muted {
					t.Fatalf("rename changed mute: %d %v", status, body)
				}
				check(muted)
			}
			if status, _ := doJSON(t, "PATCH", url, map[string]any{"notifications_muted": "true"}); status != http.StatusBadRequest {
				t.Fatalf("invalid mute returned %d", status)
			}
			if status, _ := doJSON(t, "PATCH", srv.URL+scope.list+"/999999", map[string]any{"notifications_muted": true}); status != http.StatusNotFound {
				t.Fatalf("unknown scope returned %d", status)
			}
			check(false)
		})
	}
}
