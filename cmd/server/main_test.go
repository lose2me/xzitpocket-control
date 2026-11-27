package main

import (
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAHandlerFallsBackToIndexForRoutes(t *testing.T) {
	static := fstest.MapFS{
		"index.html":    {Data: []byte("<html>console</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	}
	handler := spaHandler(static)

	cases := []struct {
		method, path string
		status       int
		body         string
		contentType  string
	}{
		{http.MethodGet, "/users", http.StatusOK, "<html>console</html>", "text/html; charset=utf-8"},
		{http.MethodHead, "/users", http.StatusOK, "", "text/html; charset=utf-8"},
		{http.MethodPost, "/users", http.StatusNotFound, "", ""},
		{http.MethodGet, "/assets/app.js", http.StatusOK, "console.log(1)", "text/javascript"},
		{http.MethodGet, "/missing.js", http.StatusNotFound, "", ""},
		{http.MethodGet, "/api/v1/users", http.StatusNotFound, "", ""},
	}
	for _, tc := range cases {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		handler.ServeHTTP(recorder, req)
		if recorder.Code != tc.status {
			t.Fatalf("%s %s status = %d, want %d", tc.method, tc.path, recorder.Code, tc.status)
		}
		if tc.body != "" && recorder.Body.String() != tc.body {
			t.Fatalf("%s %s body = %q", tc.method, tc.path, recorder.Body.String())
		}
		if tc.contentType != "" && !strings.HasPrefix(recorder.Header().Get("Content-Type"), tc.contentType) {
			t.Fatalf("%s %s content type = %q", tc.method, tc.path, recorder.Header().Get("Content-Type"))
		}
	}
}
