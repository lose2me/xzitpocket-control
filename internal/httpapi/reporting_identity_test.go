package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	controlcrypto "xzitpocket-control/internal/crypto"
)

func TestReportingRequiresMatchingStudent(t *testing.T) {
	ts, headers, _ := newAdminServer(t)
	// Session-authenticated uploads and state changes share the identity check,
	// including methods with no JSON body. Device-scoped telemetry must stay
	// reachable for builds that predate app 2.2.0.
	for _, tc := range []struct{ path, method string }{
		{"/share-codes", http.MethodPost},
		{"/library/cdks/redeem", http.MethodPost},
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
// telemetry calls they depend on must keep working, while creating a share code gets a 426
// that tells them to upgrade.
func TestLegacyClientWithoutStudentHeader(t *testing.T) {
	ts, headers, admin := newAdminServer(t)

	status, _, raw := rawRequest(t, ts.URL+"/api/v1/share-codes", http.MethodPost, mustJSON(map[string]any{"items": []any{}}), map[string]string{"Authorization": headers["Authorization"]})
	if status != http.StatusUpgradeRequired {
		t.Fatalf("share-code creation without header = %d, want 426", status)
	}
	if code := errorCode(t, raw); code != "client_update_required" {
		t.Fatalf("share-code creation error code = %q", code)
	}

	// Registration, login, refresh and telemetry must reach their handlers.
	device := newTestDevice(t, "legacy-device")
	status, _, raw = rawRequest(t, ts.URL+"/api/v1/devices/register", http.MethodPost, mustJSON(map[string]any{"installation_id": device.installation}), nil)
	assertNotGated(t, "device register", status, raw)

	for _, path := range []string{"/auth/login-eligibility", "/auth/assertions", "/auth/challenges", "/auth/refresh"} {
		status, _, raw = rawRequest(t, ts.URL+"/api/v1"+path, http.MethodPost, mustJSON(map[string]any{"student_id": "20260001", "refresh_token": "bogus"}), nil)
		assertNotGated(t, path, status, raw)
	}

	registerDevice(t, ts.URL, device)
	for _, profile := range []struct{ college, class string }{
		{"", ""},
		{"计算机学院", "计科2301"},
	} {
		challenge := requestWithHeaders(t, ts.URL+"/api/v1/auth/challenges", http.MethodPost, nil, map[string]string{"Authorization": "Device " + device.token})
		asserted := time.Now().UTC().Format(time.RFC3339)
		alias := controlcrypto.StudentAlias(testStudent)
		body := loginBody(challenge, device, testStudent, alias, "测试用户", profile.college, profile.class, "", asserted)
		fields := []string{"xzitpocket-control-login", challenge["challenge_id"].(string), challenge["challenge"].(string), device.serial, testStudent, alias, "测试用户"}
		if profile.college != "" {
			fields = append(fields, profile.college, profile.class)
		}
		signature := sign(t, device.priv, lines(append(fields, asserted)...))
		signedHeaders := loginHeaders(device, testStudent, signature, asserted)
		delete(signedHeaders, "X-Student-ID")

		body["major_name"] = "签名之外的专业"
		if status := requestStatus(t, ts.URL+"/api/v1/auth/assertions", http.MethodPost, body, signedHeaders); status != http.StatusUnauthorized {
			t.Fatalf("legacy assertion accepted unsigned major, status = %d", status)
		}
		delete(body, "major_name")
		body["college_name"] = "变更学院"
		if status := requestStatus(t, ts.URL+"/api/v1/auth/assertions", http.MethodPost, body, signedHeaders); status != http.StatusUnauthorized {
			t.Fatalf("legacy assertion accepted changed college, status = %d", status)
		}
		body["college_name"] = profile.college
		session := requestWithHeaders(t, ts.URL+"/api/v1/auth/assertions", http.MethodPost, body, signedHeaders)
		access, ok := session["access_token"].(string)
		if !ok || access == "" {
			t.Fatalf("legacy assertion did not establish a session: %#v", session)
		}
		events := []any{map[string]any{"event_id": challenge["challenge_id"], "type": "app_start", "occurred_at": asserted}}
		if status, _, raw = rawRequest(t, ts.URL+"/api/v1/telemetry/events", http.MethodPost, mustJSON(events), map[string]string{"Authorization": "Bearer " + access}); status != http.StatusAccepted {
			t.Fatalf("legacy telemetry = %d (%s), want 202", status, raw)
		}
	}
	metrics := requestWithHeaders(t, ts.URL+"/api/v1/admin/metrics/overview", http.MethodGet, nil, map[string]string{"Authorization": admin})
	for _, field := range []string{"dau", "wau", "mau"} {
		if metrics[field] != float64(1) {
			t.Fatalf("%s = %v, want one legacy account across both sign-ins", field, metrics[field])
		}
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
