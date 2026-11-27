package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestReportingRequiresMatchingStudent(t *testing.T) {
	ts, headers, _ := newAdminServer(t)
	for _, tc := range []struct {
		name, student string
		status        int
	}{
		// A build older than app 2.2.0 cannot send the header: tell it to update.
		{"missing", "", http.StatusUpgradeRequired},
		{"invalid", "other student", http.StatusBadRequest},
		{"different account", "20260002", http.StatusForbidden},
		{"matching account", "20260001", http.StatusAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestHeaders := map[string]string{"Authorization": headers["Authorization"], "X-Student-ID": tc.student}
			body := map[string]any{"items": []any{map[string]string{"code": "C1", "name": "课程"}}}
			if got := requestStatus(t, ts.URL+"/api/v1/courses", http.MethodPost, body, requestHeaders); got != tc.status {
				t.Fatalf("course upload = %d, want %d", got, tc.status)
			}
		})
	}
	// Session-authenticated uploads and state changes share the identity check,
	// including methods with no JSON body. Telemetry and error reports are
	// deliberately excluded: they are device-scoped and must stay reachable for
	// builds that predate app 2.2.0.
	for _, tc := range []struct{ path, method string }{
		{"/share-codes", http.MethodPost},
		{"/library/cdks/redeem", http.MethodPost},
		{"/resource-center/submissions", http.MethodPost},
		{"/resource-center/submissions/ticket/complete", http.MethodPost},
		{"/resource-center/submissions/ticket", http.MethodDelete},
		{"/auth/revoke", http.MethodPost},
	} {
		got := requestStatus(t, ts.URL+"/api/v1"+tc.path, tc.method, nil, map[string]string{"Authorization": headers["Authorization"], "X-Student-ID": "20260002"})
		if got != http.StatusForbidden {
			t.Errorf("%s %s accepted another account: %d", tc.method, tc.path, got)
		}
	}
}

// TestLegacyClientWithoutStudentHeader covers builds shipped before app 2.2.0:
// they never send X-Student-ID, so the sign-in, refresh, registration and
// telemetry calls they depend on must keep working, while uploads get a 426
// that tells them to upgrade.
func TestLegacyClientWithoutStudentHeader(t *testing.T) {
	ts, headers, _ := newAdminServer(t)

	status, _, raw := rawRequest(t, ts.URL+"/api/v1/courses", http.MethodPost, mustJSON(map[string]any{"items": []any{}}), map[string]string{"Authorization": headers["Authorization"]})
	if status != http.StatusUpgradeRequired {
		t.Fatalf("course upload without header = %d, want 426", status)
	}
	if code := errorCode(t, raw); code != "client_update_required" {
		t.Fatalf("course upload error code = %q", code)
	}

	// Registration, login, refresh and telemetry must reach their handlers.
	device := newTestDevice(t, "legacy-device")
	status, _, raw = rawRequest(t, ts.URL+"/api/v1/devices/register", http.MethodPost, mustJSON(map[string]any{"installation_id": device.installation}), nil)
	assertNotGated(t, "device register", status, raw)

	for _, path := range []string{"/auth/login-eligibility", "/auth/assertions", "/auth/challenges", "/auth/refresh"} {
		status, _, raw = rawRequest(t, ts.URL+"/api/v1"+path, http.MethodPost, mustJSON(map[string]any{"student_id": "20260001", "refresh_token": "bogus"}), nil)
		assertNotGated(t, path, status, raw)
	}

	events := []any{map[string]any{"event_id": "legacy-1", "type": "app_start", "occurred_at": time.Now().UTC().Format(time.RFC3339)}}
	if status, _, raw = rawRequest(t, ts.URL+"/api/v1/telemetry/events", http.MethodPost, mustJSON(events), map[string]string{"Authorization": headers["Authorization"]}); status != http.StatusAccepted {
		t.Fatalf("legacy telemetry = %d (%s), want 202", status, raw)
	}
}

func assertNotGated(t *testing.T, name string, status int, raw string) {
	t.Helper()
	if status == http.StatusUpgradeRequired || errorCode(t, raw) == "student_id_required" {
		t.Fatalf("%s was rejected by the student identity gate: %d %s", name, status, raw)
	}
}

func errorCode(t *testing.T, raw string) string {
	t.Helper()
	var out struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out.Error.Code
}
