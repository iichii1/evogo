package minio_storage

import (
	"context"
	storage_interfaces "github.com/evolution-foundation/evolution-go/pkg/storage/interfaces"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestPrivateMedia(t *testing.T) {
	scope := storage_interfaces.MediaScope{InstanceID: uuid.NewString(), SessionID: uuid.New()}
	name := uuid.NewString() + ".png"
	path := "/private-media/evolution-go-medias/" + scope.InstanceID + "/" + scope.SessionID.String() + "/" + name
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("policy") {
			t.Error("the application must not manage the bucket policy")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != path || r.Header.Get("Authorization") == "" {
			t.Error("unexpected object or missing authentication")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("Content-Type") != "image/png" {
				t.Error("missing media type")
			}
			_, _ = io.Copy(io.Discard, r.Body)
		case http.MethodHead:
			w.Header().Set("Last-Modified", "Mon, 02 Jan 2006 15:04:05 GMT")
			w.Header().Set("Content-Length", "3")
		default:
			t.Error("unexpected storage operation")
		}
	}))
	defer srv.Close()

	output, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	original := os.Stdout
	os.Stdout = output
	defer func() { os.Stdout = original }()
	store, err := NewMinioMediaStorage(strings.TrimPrefix(srv.URL, "http://"), "test", "test", "private-media", "us-east-1", false)
	if err != nil {
		t.Fatal("failed to initialize storage")
	}
	ctx := context.Background()
	first, err := store.Store(ctx, scope, []byte("png"), name, "image/png")
	if err != nil {
		t.Fatal("upload failed")
	}
	renewed, err := store.GetURL(ctx, scope, name)
	if err != nil {
		t.Fatal("renewal failed")
	}
	for _, link := range []string{first, renewed} {
		u, err := url.Parse(link)
		if err != nil || u.Path != path || u.Query().Get("X-Amz-Signature") == "" || u.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
			t.Fatal("missing signed object URL")
		}
		if u.Query().Get("X-Amz-Expires") != "900" {
			t.Error("expected a 15 minute expiry")
		}
	}
	if stat, err := output.Stat(); err != nil || stat.Size() != 0 {
		t.Error("storage must not print signed URLs")
	}
}

func TestRejectUnscopedPath(t *testing.T) {
	a := storage_interfaces.MediaScope{InstanceID: uuid.NewString(), SessionID: uuid.New()}
	for _, name := range []string{"other/example.png", "../example.png", "", "example.png", uuid.NewString() + ".a/b"} {
		if _, err := resolveFilePath(a, name); err == nil {
			t.Error("accepted an unscoped object name")
		}
	}
	name := uuid.NewString() + ".png"
	first, err := resolveFilePath(a, name)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []storage_interfaces.MediaScope{{InstanceID: uuid.NewString(), SessionID: a.SessionID}, {InstanceID: a.InstanceID, SessionID: uuid.New()}} {
		other, err := resolveFilePath(scope, name)
		if err != nil || first == other {
			t.Error("object namespace is shared")
		}
		if _, err := resolveFilePath(scope, first); err == nil {
			t.Error("accepted foreign path")
		}
	}
	m := &MinioMediaStorage{}
	if _, err := m.GetURL(context.Background(), a, first); err == nil {
		t.Error("signed a raw path")
	}
	if err := m.Delete(context.Background(), a, first); err == nil {
		t.Error("deleted a raw path")
	}
	if _, err := m.Store(context.Background(), storage_interfaces.MediaScope{}, nil, name, "image/png"); err == nil {
		t.Error("accepted missing scope")
	}
}
