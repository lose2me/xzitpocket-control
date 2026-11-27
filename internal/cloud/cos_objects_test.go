package cloud

import (
	"context"

	"io"
	"net/http"
	"strings"
	"testing"
)

func newStubCOS(t *testing.T, handle func(*http.Request) (*http.Response, error)) (*COSClient, *http.Request) {
	t.Helper()
	client := NewCOSClient("AKIDtest", "secretkey", "bucket-1250000000", "ap-shanghai")
	captured := &http.Request{}
	client.HTTP = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		*captured = *req
		return handle(req)
	})}
	return client, captured
}

func TestCosObjectLifecycle(t *testing.T) {
	ctx := context.Background()
	client, captured := newStubCOS(t, func(req *http.Request) (*http.Response, error) {
		switch req.Method {
		case http.MethodPut:
			return stubResponse(http.StatusOK, ""), nil
		case http.MethodGet:
			resp := stubResponse(http.StatusOK, "%PDF-1.7 body")
			resp.ContentLength = 13
			return resp, nil
		case http.MethodHead:
			resp := stubResponse(http.StatusOK, "")
			resp.ContentLength = 4096
			resp.Header.Set("ETag", `"abc123"`)
			return resp, nil
		case http.MethodDelete:
			return stubResponse(http.StatusNoContent, ""), nil
		}
		return stubResponse(http.StatusNotImplemented, ""), nil
	})

	if err := client.PutObject(ctx, "/books/x/original.pdf", "application/pdf", []byte("%PDF")); err != nil {
		t.Fatal(err)
	}
	if captured.Method != http.MethodPut || captured.URL.Path != "/books/x/original.pdf" || captured.Host != "bucket-1250000000.cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("put request = %+v", captured)
	}
	if !strings.Contains(captured.Header.Get("Authorization"), "q-header-list=content-type;host") {
		t.Fatalf("put authorization = %q", captured.Header.Get("Authorization"))
	}

	stream, err := client.GetObject(ctx, "books/x/original.pdf")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(stream.Body)
	stream.Body.Close()
	if string(body) != "%PDF-1.7 body" {
		t.Fatalf("get body = %q", body)
	}

	size, err := client.HeadObject(ctx, "books/x/original.pdf")
	if err != nil || size != 4096 {
		t.Fatalf("head = %d, %v", size, err)
	}
	size, etag, err := client.HeadObjectInfo(ctx, "books/x/original.pdf")
	if err != nil || size != 4096 || etag != "abc123" {
		t.Fatalf("head info = %d %q %v", size, etag, err)
	}

	if err := client.CopyObject(ctx, "submissions/a.pdf", "books/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if captured.URL.Path != "/books/a.pdf" || captured.Header.Get("x-cos-copy-source") == "" {
		t.Fatalf("copy request = %+v", captured)
	}

	if err := client.DeleteObject(ctx, "books/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if captured.URL.Path != "/books/a.pdf" {
		t.Fatalf("delete path = %q", captured.URL.Path)
	}
}
