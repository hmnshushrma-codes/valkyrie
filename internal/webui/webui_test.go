package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestVoiceClipsServedAsAudio(t *testing.T) {
	files := fstest.MapFS{
		"index.html":          {Data: []byte("<!doctype html>")},
		"voice/tara/done.m4a": {Data: []byte("\x00\x00\x00\x18ftypM4A ")},
	}
	rec := httptest.NewRecorder()
	Handler(files).ServeHTTP(rec, httptest.NewRequest("GET", "/voice/tara/done.m4a", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mp4" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}
