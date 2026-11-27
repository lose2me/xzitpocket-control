package httpapi

import (
	"io"

	"net/http"

	"strings"
	"testing"
)

func rawRequest(t *testing.T, endpoint, method, body string, headers map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, endpoint, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(raw)
}

func TestRateLimitedEndpoints(t *testing.T) {
	f := newAdminFixture(t, http.NotFoundHandler())
	user := f.headers
	status := 0
	for i := 0; i < 31; i++ {
		status = requestStatus(t, f.server.URL+"/api/v1/share-codes", http.MethodPost, map[string]any{"suffix": "1", "data": map[string]any{"i": i}}, user)
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("share-code rate limit = %d", status)
	}
	limited := requestWithHeaders(t, f.server.URL+"/api/v1/admin/session", http.MethodPost, map[string]string{"key": "test-password"}, nil)
	if limited["access_token"] == nil {
		t.Fatalf("admin login = %#v", limited)
	}
}
