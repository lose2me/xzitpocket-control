package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// adminRoutes lists every administrator route with a method. Requests without
// a token must be rejected before the handler runs.
var adminRoutes = []struct {
	method string
	path   string
	body   any
}{
	{http.MethodGet, "/api/v1/admin/me", nil},
	{http.MethodDelete, "/api/v1/admin/session", nil},
	{http.MethodGet, "/api/v1/admin/admins", nil},
	{http.MethodPost, "/api/v1/admin/admins", map[string]any{}},
	{http.MethodPut, "/api/v1/admin/admins/x", map[string]any{}},
	{http.MethodDelete, "/api/v1/admin/admins/x", nil},
	{http.MethodGet, "/api/v1/admin/metrics/overview", nil},
	{http.MethodGet, "/api/v1/admin/metrics/series", nil},
	{http.MethodGet, "/api/v1/admin/metrics/breakdown", nil},
	{http.MethodGet, "/api/v1/admin/cdn/stats", nil},
	{http.MethodGet, "/api/v1/admin/host/stats", nil},
	{http.MethodGet, "/api/v1/admin/buckets/stats", nil},
	{http.MethodGet, "/api/v1/admin/overview-display", nil},
	{http.MethodPut, "/api/v1/admin/overview-display", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/users", nil},
	{http.MethodGet, "/api/v1/admin/users/x", nil},
	{http.MethodPatch, "/api/v1/admin/users/x/status", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/devices", nil},
	{http.MethodPatch, "/api/v1/admin/devices/x/status", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/risk-events", nil},
	{http.MethodDelete, "/api/v1/admin/risk-events", nil},
	{http.MethodPatch, "/api/v1/admin/risk-events/x", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/audit", nil},
	{http.MethodGet, "/api/v1/admin/app/release", nil},
	{http.MethodPut, "/api/v1/admin/app/release", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/app/release-test", nil},
	{http.MethodPut, "/api/v1/admin/app/release-test", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/settings", nil},
	{http.MethodPut, "/api/v1/admin/settings", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/school-calendar", nil},
	{http.MethodPut, "/api/v1/admin/school-calendar", map[string]any{}},
	{http.MethodPut, "/api/v1/admin/school-calendar/exceptions", map[string]any{}},
	{http.MethodDelete, "/api/v1/admin/school-calendar/exceptions", nil},
	{http.MethodGet, "/api/v1/admin/question-banks", nil},
	{http.MethodPost, "/api/v1/admin/question-banks", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/question-banks/x", nil},
	{http.MethodPut, "/api/v1/admin/question-banks/x", map[string]any{}},
	{http.MethodDelete, "/api/v1/admin/question-banks/x", nil},
	{http.MethodPatch, "/api/v1/admin/question-banks/x/status", map[string]any{}},
	{http.MethodPost, "/api/v1/admin/question-banks/x/archive", nil},
	{http.MethodPost, "/api/v1/admin/question-banks/x/restore", nil},
	{http.MethodGet, "/api/v1/admin/library-cdks", nil},
	{http.MethodPost, "/api/v1/admin/library-cdks", map[string]any{}},
	{http.MethodPatch, "/api/v1/admin/library-cdks/x", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/share-codes", nil},
	{http.MethodPost, "/api/v1/admin/share-codes", map[string]any{}},
	{http.MethodGet, "/api/v1/admin/share-codes/x", nil},
	{http.MethodDelete, "/api/v1/admin/share-codes/x", nil},
}

func TestAdminRoutesRequireAuthentication(t *testing.T) {
	ts, _, _ := newAdminServer(t)
	for _, route := range adminRoutes {
		status := requestStatus(t, ts.URL+route.path, route.method, route.body, nil)
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d, want 401", route.method, route.path, status)
		}
		// A user session token is not an administrator token.
		status = requestStatus(t, ts.URL+route.path, route.method, route.body, map[string]string{"Authorization": "Bearer access"})
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s with user token = %d, want 401", route.method, route.path, status)
		}
	}
}

// userRoutes are authenticated with a user session; without one they must fail.
var userRoutes = []struct {
	method string
	path   string
	body   any
}{
	{http.MethodGet, "/api/v1/me", nil},
	{http.MethodGet, "/api/v1/me/devices", nil},
	{http.MethodPost, "/api/v1/auth/refresh", map[string]any{}},
	{http.MethodPost, "/api/v1/auth/revoke", nil},
	{http.MethodGet, "/api/v1/question-banks", nil},
	{http.MethodGet, "/api/v1/question-banks/x", nil},
	{http.MethodPost, "/api/v1/telemetry/events", []any{}},
	{http.MethodPost, "/api/v1/share-codes", map[string]any{"suffix": "1", "data": map[string]any{"a": 1}}},
	{http.MethodPost, "/api/v1/library/cdks/redeem", map[string]any{"code": "AAAAA1"}},
}

func TestUserRoutesRequireSession(t *testing.T) {
	ts, _, _ := newAdminServer(t)
	for _, route := range userRoutes {
		status := requestStatus(t, ts.URL+route.path, route.method, route.body, map[string]string{"X-Student-ID": testStudent})
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s without session = %d, want 401", route.method, route.path, status)
		}
	}
}

func TestAdminCookieSessionsRequireCSRF(t *testing.T) {
	ts, _, _ := newAdminServer(t)
	login := request(t, ts.URL+"/api/v1/admin/session", http.MethodPost, map[string]string{"key": "test-password"}, nil)
	adminCookie := login["access_token"].(string)
	csrf := login["csrf_token"].(string)
	cookieHeader := "control_admin=" + adminCookie + "; control_csrf=" + csrf

	// Reading with cookies works without the CSRF header.
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/admin/me", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", cookieHeader)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cookie me = %d", resp.StatusCode)
	}

	cookieRequest := func(method, path, cookie, token string) int {
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Cookie", cookie)
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if status := cookieRequest(http.MethodPut, "/api/v1/admin/app/release", cookieHeader, ""); status != http.StatusForbidden {
		t.Fatalf("cookie write without csrf = %d", status)
	}
	if status := cookieRequest(http.MethodPut, "/api/v1/admin/app/release", cookieHeader, "wrong"); status != http.StatusForbidden {
		t.Fatalf("cookie write with wrong csrf = %d", status)
	}
	if status := cookieRequest(http.MethodPut, "/api/v1/admin/app/release", "control_admin="+adminCookie, csrf); status != http.StatusForbidden {
		t.Fatalf("missing csrf cookie = %d", status)
	}
	if status := cookieRequest(http.MethodPut, "/api/v1/admin/app/release", cookieHeader, csrf); status != http.StatusBadRequest {
		t.Fatalf("valid csrf should reach the handler = %d", status)
	}
	if status := cookieRequest(http.MethodDelete, "/api/v1/admin/session", cookieHeader, csrf); status != http.StatusOK {
		t.Fatalf("cookie logout = %d", status)
	}
}
