package httpapi

import (
	"context"

	"io"

	"net/http"

	"strings"
	"testing"
	"time"

	"xzitpocket-control/internal/store/sqlite"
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

func TestResourceCenterDownloadContributionGate(t *testing.T) {
	f := newAdminFixture(t, http.NotFoundHandler())
	ctx := context.Background()
	now := time.Now().UTC()
	resource, err := f.store.CreateResource(ctx, sqlite.ResourceInput{Name: "试卷.pdf", CourseCode: "C1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	textbook, err := f.store.CreateTextbook(ctx, sqlite.TextbookInput{Name: "教材", CourseCodes: []string{"C1"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	cfg := f.app.Cfg
	cfg.DownloadMinContributions = 1
	f.app.SetConfigForTesting(cfg)

	for _, path := range []string{
		"/api/v1/resources/" + resource.ID + "/url",
		"/api/v1/textbooks/" + textbook.ID + "/url",
		"/api/v1/resources/" + resource.ID + "/ai?mode=basic",
	} {
		if status := requestStatus(t, f.server.URL+path, http.MethodGet, nil, f.headers); status != http.StatusForbidden {
			t.Fatalf("%s below the contribution threshold = %d, want 403", path, status)
		}
	}
	if status := requestStatus(t, f.server.URL+"/api/v1/resources/"+resource.ID+"/url", http.MethodGet, nil, nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download = %d", status)
	}
	// Admin downloads are not gated by the app policy.
	if status := requestStatus(t, f.server.URL+"/api/v1/admin/resources/"+resource.ID+"/download", http.MethodGet, nil, map[string]string{"Authorization": f.token}); status == http.StatusForbidden {
		t.Fatal("admin download should not be blocked by the app gate")
	}

	// One credited resource unlocks the app downloads.
	if err := f.store.SetResourceContributor(ctx, resource.ID, "user"); err != nil {
		t.Fatal(err)
	}
	if status := requestStatus(t, f.server.URL+"/api/v1/resources/"+resource.ID+"/url", http.MethodGet, nil, f.headers); status == http.StatusForbidden {
		t.Fatal("resource download should pass the gate")
	}
	if status := requestStatus(t, f.server.URL+"/api/v1/textbooks/"+textbook.ID+"/url", http.MethodGet, nil, f.headers); status == http.StatusForbidden {
		t.Fatal("textbook download should pass the gate")
	}
	if status := requestStatus(t, f.server.URL+"/api/v1/resources/"+resource.ID+"/ai?mode=basic", http.MethodGet, nil, f.headers); status != http.StatusOK {
		t.Fatalf("AI access after unlocking = %d", status)
	}
}
