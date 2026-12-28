package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func TestShouldSkipVideoURLSSRFValidation(t *testing.T) {
	cases := []struct {
		mode model.VideoFetchMode
		want bool
	}{
		{model.VideoFetchModeChannelDownload, true},
		{model.VideoFetchModeProviderContent, true},
		{model.VideoFetchModeDirectURL, false},
		{"", false},
	}

	for _, tc := range cases {
		if got := shouldSkipVideoURLSSRFValidation(tc.mode); got != tc.want {
			t.Fatalf("mode=%q: got %v, want %v", tc.mode, got, tc.want)
		}
	}
}

func TestStreamUpstreamVideo(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("200 OK full video", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "video/mp4")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fake-mp4-bytes"))
		}))
		defer upstream.Close()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_1/content", nil)

		req, _ := http.NewRequest(http.MethodGet, upstream.URL, nil)
		streamUpstreamVideo(c, upstream.Client(), req, upstream.URL)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if rec.Body.String() != "fake-mp4-bytes" {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
		if rec.Header().Get("Content-Type") != "video/mp4" {
			t.Fatalf("unexpected content-type: %q", rec.Header().Get("Content-Type"))
		}
	})

	t.Run("Range header and 206 Partial Content", func(t *testing.T) {
		var gotRange string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotRange = r.Header.Get("Range")
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Range", "bytes 0-3/14")
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("fake"))
		}))
		defer upstream.Close()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_1/content", nil)
		c.Request.Header.Set("Range", "bytes=0-3")

		req, _ := http.NewRequest(http.MethodGet, upstream.URL, nil)
		streamUpstreamVideo(c, upstream.Client(), req, upstream.URL)

		if gotRange != "bytes=0-3" {
			t.Fatalf("expected Range header forwarded, got %q", gotRange)
		}
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("expected 206, got %d", rec.Code)
		}
		if rec.Header().Get("Content-Range") != "bytes 0-3/14" {
			t.Fatalf("unexpected Content-Range: %q", rec.Header().Get("Content-Range"))
		}
		if rec.Body.String() != "fake" {
			t.Fatalf("unexpected partial body: %q", rec.Body.String())
		}
	})

	for _, status := range []int{http.StatusGone, http.StatusNotFound} {
		t.Run("expired upstream status mapped to 410", func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer upstream.Close()

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_expired/content", nil)

			req, _ := http.NewRequest(http.MethodGet, upstream.URL, nil)
			streamUpstreamVideo(c, upstream.Client(), req, upstream.URL)

			if rec.Code != http.StatusGone {
				t.Fatalf("upstream %d: expected 410, got %d", status, rec.Code)
			}
			var body struct {
				Error struct {
					Type string `json:"type"`
				} `json:"error"`
			}
			if err := common.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal response failed: %v", err)
			}
			if body.Error.Type != "video_expired" {
				t.Fatalf("expected error.type=video_expired, got %q", body.Error.Type)
			}
		})
	}

	t.Run("500 upstream returns 502", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer upstream.Close()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/guest/videos/task_err/content", nil)

		req, _ := http.NewRequest(http.MethodGet, upstream.URL, nil)
		streamUpstreamVideo(c, upstream.Client(), req, upstream.URL)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("expected 502, got %d", rec.Code)
		}
	})
}
