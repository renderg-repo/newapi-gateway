package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalStoragePutOpenRangeDelete(t *testing.T) {
	dir := t.TempDir()
	st, err := NewLocalStorage(dir)
	require.NoError(t, err)
	require.Equal(t, "local", st.Name())

	payload := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	key := "studio/works/2026/12/req-1/video.mp4"
	ctx := context.Background()

	require.NoError(t, st.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "video/mp4"))

	// Full read
	res, err := st.Open(ctx, key, "")
	require.NoError(t, err)
	require.False(t, res.Partial)
	require.Equal(t, "video/mp4", res.ContentType)
	require.Equal(t, int64(len(payload)), res.TotalSize)
	got, err := io.ReadAll(res.Body)
	require.NoError(t, res.Body.Close())
	require.NoError(t, err)
	require.Equal(t, payload, got)

	// Partial Range 206 read
	res2, err := st.Open(ctx, key, "bytes=10-19")
	require.NoError(t, err)
	require.True(t, res2.Partial)
	require.Equal(t, int64(10), res2.Start)
	require.Equal(t, int64(19), res2.End)
	require.Equal(t, int64(10), res2.ContentLength)
	part, err := io.ReadAll(res2.Body)
	require.NoError(t, res2.Body.Close())
	require.NoError(t, err)
	require.Equal(t, "abcdefghij", string(part))

	// Suffix range
	res3, err := st.Open(ctx, key, "bytes=-4")
	require.NoError(t, err)
	require.True(t, res3.Partial)
	tail, err := io.ReadAll(res3.Body)
	require.NoError(t, res3.Body.Close())
	require.NoError(t, err)
	require.Equal(t, "wxyz", string(tail))

	// Invalid range
	_, err = st.Open(ctx, key, "bytes=999-1000")
	require.ErrorIs(t, err, ErrInvalidRange)

	// Path traversal rejected
	require.ErrorIs(t, st.Put(ctx, "../escape.mp4", bytes.NewReader(payload), int64(len(payload)), "video/mp4"), ErrInvalidKey)
	_, err = st.Open(ctx, "../escape.mp4", "")
	require.ErrorIs(t, err, ErrInvalidKey)

	// Delete & verify not found
	require.NoError(t, st.Delete(ctx, key))
	require.NoError(t, st.Delete(ctx, key)) // idempotent
	_, err = st.Open(ctx, key, "")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestS3StorageSigV4AndRange(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	var seenAuth []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		require.True(t, strings.HasPrefix(auth, "AWS4-HMAC-SHA256 "), "missing SigV4 header: %s", auth)
		require.Equal(t, unsignedPayloadHash, r.Header.Get("X-Amz-Content-Sha256"))
		mu.Lock()
		seenAuth = append(seenAuth, r.Method+" "+r.URL.Path)
		mu.Unlock()

		switch r.Method {
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			mu.Lock()
			objects[r.URL.Path] = body
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			mu.Lock()
			data, ok := objects[r.URL.Path]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			if rng := r.Header.Get("Range"); rng != "" {
				start, end, partial, err := ParseSingleByteRange(rng, int64(len(data)))
				if err != nil {
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				if partial {
					chunk := data[start : end+1]
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
					w.Header().Set("Content-Length", fmt.Sprintf("%d", len(chunk)))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(chunk)
					return
				}
			}
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			mu.Lock()
			delete(objects, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	st, err := NewS3Storage(S3Config{
		Endpoint:  srv.URL,
		Region:    "cn-hangzhou",
		Bucket:    "star-studio",
		AccessKey: "AKIA_TEST",
		SecretKey: "SECRET_TEST",
		PathStyle: true,
		Prefix:    "prod",
	})
	require.NoError(t, err)
	require.Equal(t, "s3", st.Name())

	ctx := context.Background()
	key := "studio/works/2026/12/req-2/video.mp4"
	data := []byte("hello-s3-video-content-0123456789")

	require.NoError(t, st.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "video/mp4"))

	res, err := st.Open(ctx, key, "bytes=6-13")
	require.NoError(t, err)
	require.True(t, res.Partial)
	require.Equal(t, int64(6), res.Start)
	require.Equal(t, int64(13), res.End)
	require.Equal(t, int64(len(data)), res.TotalSize)
	part, err := io.ReadAll(res.Body)
	require.NoError(t, res.Body.Close())
	require.NoError(t, err)
	require.Equal(t, "s3-video", string(part))

	require.NoError(t, st.Delete(ctx, key))
	_, err = st.Open(ctx, key, "")
	require.ErrorIs(t, err, ErrNotFound)

	require.Contains(t, seenAuth, "PUT /star-studio/prod/studio/works/2026/12/req-2/video.mp4")
}
