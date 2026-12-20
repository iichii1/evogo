package message_handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	message_service "github.com/evolution-foundation/evolution-go/pkg/message/service"
	"github.com/gin-gonic/gin"
	"github.com/vincent-petithory/dataurl"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestMediaStreamContract(t *testing.T) {
	for _, mime := range []string{"image/png", "audio/ogg; codecs=opus", "application/octet-stream"} {
		for _, n := range []int{0, 1, 2, 3, 49151, 49152, 49153, 245761} {
			raw := bytes.Repeat([]byte{0xab}, n)
			var buf bytes.Buffer
			if err := streamMedia(t.Context(), &buf, bytes.NewReader(raw), mime, "time"); err != nil {
				t.Fatal(err)
			}
			expected, _ := json.Marshal(map[string]any{"message": "success", "data": map[string]string{"base64": dataurl.New(raw, mime).String(), "timestamp": "time"}})
			if !bytes.Equal(expected, buf.Bytes()) {
				t.Fatalf("contract changed for %s at %d bytes", mime, n)
			}
		}
	}
}

type stopWriter struct {
	calls  int
	cancel context.CancelFunc
}

func (w *stopWriter) Write(b []byte) (int, error) { w.calls++; w.cancel(); return len(b), nil }
func TestStreamStopsBeforeReadingOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &stopWriter{cancel: cancel}
	r := bytes.NewReader([]byte("test"))
	if !errors.Is(streamMedia(ctx, w, r, "image/png", ""), context.Canceled) || r.Len() != 4 || w.calls != 1 {
		t.Fatal("ignored cancellation")
	}
}
func BenchmarkMediaEncoding(b *testing.B) {
	raw := make([]byte, 8<<20)
	b.Run("buffered", func(b *testing.B) {
		for b.Loop() {
			body, err := json.Marshal(map[string]any{"message": "success", "data": map[string]string{"base64": dataurl.New(raw, "application/octet-stream").String(), "timestamp": "time"}})
			if err != nil {
				b.Fatal(err)
			}
			io.Discard.Write(body)
		}
	})
	b.Run("stream", func(b *testing.B) {
		for b.Loop() {
			if err := streamMedia(b.Context(), io.Discard, bytes.NewReader(raw), "application/octet-stream", "time"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

type fakeMediaService struct {
	message_service.MessageService
	file *message_service.MediaFile
	err  error
}

func (s fakeMediaService) DownloadMedia(_ *message_service.DownloadMediaStruct, _ *instance_model.Instance, _ *http.Request) (*message_service.MediaFile, string, error) {
	return s.file, "time", s.err
}
func TestMediaHTTP(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{{nil, 200}, {message_service.ErrMediaGone, 410}, {message_service.ErrMediaRetryTimeout, 504}, {message_service.ErrInvalidMediaInfo, 400}} {
		raw := bytes.Repeat([]byte{42}, 131075)
		service := fakeMediaService{err: tc.err}
		if tc.err == nil {
			file, err := os.CreateTemp(t.TempDir(), "media")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = file.Write(raw); err != nil {
				t.Fatal(err)
			}
			if _, err = file.Seek(0, 0); err != nil {
				t.Fatal(err)
			}
			service.file = &message_service.MediaFile{File: file, MIME: "video/mp4"}
		}
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest("POST", "/message/downloadmedia", bytes.NewBufferString(`{"message":{}}`))
		ctx.Set("instance", &instance_model.Instance{Id: "test"})
		h := messageHandler{messageService: service}
		h.DownloadMedia(ctx)
		if w.Code != tc.status {
			t.Fatalf("status %d expected %d", w.Code, tc.status)
		}
		if tc.err == nil {
			if _, err := os.Stat(service.file.Name()); !os.IsNotExist(err) {
				t.Error("file retained")
			}
			var response struct {
				Data    struct{ Base64 string }
				Message string
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Data.Base64 != dataurl.New(raw, "video/mp4").String() || response.Message != "success" {
				t.Error("incompatible HTTP response")
			}
		}
	}
}
