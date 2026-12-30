package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/storage"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStudioArchiveLifecycleRangeAndACL(t *testing.T) {
	setupGuestTrialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.StudioWork{}, &model.Task{}, &model.GuestTrialTask{}))

	redisOld := common.RedisEnabled
	common.RedisEnabled = false
	memOld := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = redisOld
		common.MemoryCacheEnabled = memOld
		service.ConfigureStudioArchiver(nil, storage.Config{})
	})
	service.InitHttpClient()

	// Prepare fake video bytes (use a tiny real sample if available, else synthetic MP4 bytes).
	fakeVideo := []byte("ftypisom-studio-archive-video-payload-0123456789abcdefghijklmnopqrstuvwxyz-END")
	var upstreamGone atomic.Bool
	var upstreamFail502 atomic.Bool
	var upstreamHits atomic.Int32
	const channelSecret = "channel-secret-token-xyz"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		// Verify VideoProxy auth header is reused by StudioArchiver for ProviderContent channels.
		if r.Header.Get("Authorization") != "Bearer "+channelSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if upstreamFail502.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if upstreamGone.Load() {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fakeVideo)
	}))
	defer upstream.Close()

	ch := model.Channel{
		Type:    constant.ChannelTypeSora,
		Status:  common.ChannelStatusEnabled,
		Name:    "archive-test-ch",
		BaseURL: &upstream.URL,
		Key:     channelSecret,
		Group:   "default",
		Models:  "minimax-h3-1080p",
	}
	require.NoError(t, model.DB.Create(&ch).Error)

	userA := model.User{Username: "archive_a", AffCode: "arca", Status: common.UserStatusEnabled, Group: "default"}
	userB := model.User{Username: "archive_b", AffCode: "arcb", Status: common.UserStatusEnabled, Group: "default"}
	userDisabled := model.User{Username: "archive_dis", AffCode: "arcd", Status: common.UserStatusDisabled, Group: "default"}
	require.NoError(t, model.DB.Create(&userA).Error)
	require.NoError(t, model.DB.Create(&userB).Error)
	require.NoError(t, model.DB.Create(&userDisabled).Error)

	localDir := t.TempDir()
	st, err := storage.NewLocalStorage(localDir)
	require.NoError(t, err)
	cfg := storage.Config{
		Driver:        "local",
		LocalDir:      localDir,
		WriteEnabled:  true,
		ReadEnabled:   true,
		RetentionDays: 30,
		FFmpegPath:    "nonexistent-ffmpeg-binary-for-test", // verify cover failure never blocks video readiness
	}
	service.ConfigureStudioArchiver(st, cfg)

	now := time.Now().Unix()
	taskID := "task_archive_001"
	task := model.Task{
		TaskID:     taskID,
		UserId:     userA.Id,
		ChannelId:  ch.Id,
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		Quota:      150000,
		FinishTime: now,
		PrivateData: model.TaskPrivateData{
			VideoFetchMode: model.VideoFetchModeProviderContent,
			UpstreamTaskID: "up_001",
		},
	}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Create(&model.GuestTrialTask{
		GuestID: "guest-ignored",
		UserID:  userA.Id,
		TaskID:  taskID,
		Model:   "minimax-h3-1080p",
		Status:  model.GuestTrialStatusCompleted,
	}).Error)

	reqID := "11111111-2222-3333-4444-555555555555"
	work := model.StudioWork{
		SubmitterScope: "u:a",
		RequestID:      reqID,
		RequestHash:    "hash1",
		UserID:         userA.Id,
		SubmitStatus:   "accepted",
		TaskID:         &taskID,
		Mode:           "t2v",
		Model:          "minimax-h3-1080p",
		Prompt:         "cyberpunk rain street",
		AspectRatio:    "16:9",
		Duration:       5,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, model.DB.Create(&work).Error)

	// 1. Archive synchronously: cover extraction fails (fake ffmpeg), yet video must still become ready.
	require.NoError(t, service.ProcessStudioWorkArchiveNow(context.Background(), work.ID))
	updated, ok, err := model.GetStudioWorkByID(work.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, model.StudioArchiveReady, updated.ArchiveState)
	require.NotEmpty(t, updated.ObjectKey)
	require.Empty(t, updated.CoverObjectKey)
	require.Contains(t, updated.ArchiveError, "cover_extract_failed")
	require.Equal(t, int64(len(fakeVideo)), updated.FileSizeBytes)
	require.Equal(t, now+30*86400, updated.ExpiresAt)
	require.Equal(t, int32(1), upstreamHits.Load())

	// 2. Simulate upstream 410 Gone: archived video must still play (full, 206 Range, download) and legacy guest endpoint works.
	upstreamGone.Store(true)

	router := gin.New()
	var currentUID int
	var currentGuest string
	router.Use(func(c *gin.Context) {
		c.Set("id", currentUID)
		if currentGuest != "" {
			c.Request.AddCookie(&http.Cookie{Name: GuestTrialCookieName, Value: currentGuest})
		}
	})
	studioGroup := router.Group("/api/studio", StudioSession)
	studioGroup.GET("/works", StudioWorks)
	studioGroup.GET("/works/:id/content", StudioWorkContent)
	studioGroup.HEAD("/works/:id/content", StudioWorkContent)
	studioGroup.GET("/works/:id/cover", StudioWorkCover)
	studioGroup.HEAD("/works/:id/cover", StudioWorkCover)
	studioGroup.DELETE("/works/:id", DeleteStudioWork)
	studioGroup.POST("/works/:id/retry-archive", RetryStudioWorkArchive)
	router.GET("/api/guest/videos/:task_id/content", GetGuestVideoContent)

	doReq := func(method, path string, headers map[string]string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		router.ServeHTTP(w, req)
		return w
	}

	// Owner A gets works list with archive metadata
	currentUID = userA.Id
	listResp := doReq("GET", "/api/studio/works?q=cyberpunk", nil)
	require.Equal(t, 200, listResp.Code, listResp.Body.String())
	require.Contains(t, listResp.Body.String(), `"archive_state":"ready"`)
	require.Contains(t, listResp.Body.String(), "/api/studio/works/"+reqID+"/content")

	// Cover-only retry while upstream is 410 must NEVER break playback of already-archived video or downgrade ready -> failed
	coverRetryResp := doReq("POST", "/api/studio/works/"+reqID+"/retry-archive", nil)
	require.Equal(t, http.StatusOK, coverRetryResp.Code)
	// Even while pending cover retry, HEAD & 206 Range read from private storage directly
	headDuringRetry := doReq("HEAD", "/api/studio/works/"+reqID+"/content", nil)
	require.Equal(t, http.StatusOK, headDuringRetry.Code)
	rangeDuringRetry := doReq("GET", "/api/studio/works/"+reqID+"/content", map[string]string{"Range": "bytes=0-15"})
	require.Equal(t, http.StatusPartialContent, rangeDuringRetry.Code)
	require.Equal(t, int32(1), upstreamHits.Load(), "cover retry must serve existing archived video without hitting upstream")
	// Running archive again with missing ffmpeg keeps video ready
	require.NoError(t, service.ProcessStudioWorkArchiveNow(context.Background(), work.ID))
	stillReady, _, _ := model.GetStudioWorkByID(work.ID)
	require.Equal(t, model.StudioArchiveReady, stillReady.ArchiveState)

	// Owner A HTTP 206 Range playback succeeds with zero upstream hits
	rangeResp := doReq("GET", "/api/studio/works/"+reqID+"/content", map[string]string{"Range": "bytes=0-15"})
	require.Equal(t, http.StatusPartialContent, rangeResp.Code)
	require.Equal(t, "bytes 0-15/78", rangeResp.Header().Get("Content-Range"))
	require.Equal(t, string(fakeVideo[:16]), rangeResp.Body.String())
	require.Equal(t, int32(1), upstreamHits.Load(), "archived 206 read must not hit upstream")

	// Owner A download sets Content-Disposition attachment
	dlResp := doReq("GET", "/api/studio/works/"+reqID+"/content?download=1", nil)
	require.Equal(t, http.StatusOK, dlResp.Code)
	require.Contains(t, dlResp.Header().Get("Content-Disposition"), "attachment; filename=\"xinghai-minimax-h3-1080p-11111111.mp4\"")
	require.Equal(t, string(fakeVideo), dlResp.Body.String())

	// Legacy guest video endpoint also serves archived copy when upstream is 410
	legacyResp := doReq("GET", "/api/guest/videos/"+taskID+"/content", map[string]string{"Range": "bytes=0-7"})
	require.Equal(t, http.StatusPartialContent, legacyResp.Code)
	require.Equal(t, string(fakeVideo[:8]), legacyResp.Body.String())

	// 3. Cross-user ACL (A07): User B, Guest, Disabled user all rejected
	currentUID = userB.Id
	require.Equal(t, http.StatusNotFound, doReq("GET", "/api/studio/works/"+reqID+"/content", nil).Code)
	require.Equal(t, http.StatusNotFound, doReq("GET", "/api/studio/works/"+reqID+"/cover", nil).Code)
	require.Equal(t, http.StatusNotFound, doReq("DELETE", "/api/studio/works/"+reqID, nil).Code)
	require.Equal(t, http.StatusNotFound, doReq("POST", "/api/studio/works/"+reqID+"/retry-archive", nil).Code)

	currentUID = 0
	currentGuest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	require.Equal(t, http.StatusNotFound, doReq("GET", "/api/studio/works/"+reqID+"/content", nil).Code)

	currentUID = userDisabled.Id
	currentGuest = ""
	require.Equal(t, http.StatusForbidden, doReq("GET", "/api/studio/works/"+reqID+"/content", nil).Code)

	// 4. Read/Write switch separation (A12)
	currentUID = userA.Id
	cfgNoWrite := cfg
	cfgNoWrite.WriteEnabled = false
	cfgNoWrite.ReadEnabled = true
	service.ConfigureStudioArchiver(st, cfgNoWrite)
	require.Equal(t, http.StatusPartialContent, doReq("GET", "/api/studio/works/"+reqID+"/content", map[string]string{"Range": "bytes=0-5"}).Code)
	require.Equal(t, http.StatusServiceUnavailable, doReq("POST", "/api/studio/works/"+reqID+"/retry-archive", nil).Code)

	cfgNoRead := cfg
	cfgNoRead.ReadEnabled = false
	service.ConfigureStudioArchiver(st, cfgNoRead)
	// Falls back to upstream which is 410 Gone
	require.Equal(t, http.StatusGone, doReq("GET", "/api/studio/works/"+reqID+"/content", nil).Code)
	service.ConfigureStudioArchiver(st, cfg)

	// 5. Retry backoff (3 failures -> stops auto-retrying; manual retry succeeds after upstream recovers)
	taskID2 := "task_archive_002"
	reqID2 := "22222222-3333-4444-5555-666666666666"
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: taskID2, UserId: userA.Id, ChannelId: ch.Id, Status: model.TaskStatusSuccess, Progress: "100%", FinishTime: now,
		PrivateData: model.TaskPrivateData{VideoFetchMode: model.VideoFetchModeProviderContent, UpstreamTaskID: "up_002"},
	}).Error)
	work2 := model.StudioWork{
		SubmitterScope: "u:a", RequestID: reqID2, RequestHash: "hash2", UserID: userA.Id,
		SubmitStatus: "accepted", TaskID: &taskID2, Mode: "t2v", Model: "minimax-h3-1080p", Prompt: "retry test",
		AspectRatio: "16:9", Duration: 5, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, model.DB.Create(&work2).Error)

	upstreamGone.Store(false)
	upstreamFail502.Store(true)
	for attempt := 1; attempt <= 3; attempt++ {
		err := service.ProcessStudioWorkArchiveNow(context.Background(), work2.ID)
		require.Error(t, err)
		w2, _, _ := model.GetStudioWorkByID(work2.ID)
		require.Equal(t, model.StudioArchiveFailed, w2.ArchiveState)
		require.Equal(t, attempt, w2.RetryCount)
		// Fast-forward next_retry_at so we can run next attempt immediately in unit test
		if attempt < 3 {
			require.Greater(t, w2.NextRetryAt, now)
			require.NoError(t, model.DB.Model(&model.StudioWork{}).Where("id = ?", work2.ID).Update("next_retry_at", now-1).Error)
		} else {
			require.Equal(t, int64(0), w2.NextRetryAt)
		}
	}
	// 4th automatic call does nothing (max retries reached)
	hitsBefore := upstreamHits.Load()
	require.NoError(t, service.ProcessStudioWorkArchiveNow(context.Background(), work2.ID))
	require.Equal(t, hitsBefore, upstreamHits.Load())

	// Manual retry resets state and succeeds once upstream recovers
	upstreamFail502.Store(false)
	retryResp := doReq("POST", "/api/studio/works/"+reqID2+"/retry-archive", nil)
	require.Equal(t, 200, retryResp.Code, retryResp.Body.String())
	require.NoError(t, service.ProcessStudioWorkArchiveNow(context.Background(), work2.ID))
	w2After, _, _ := model.GetStudioWorkByID(work2.ID)
	require.Equal(t, model.StudioArchiveReady, w2After.ArchiveState)

	// 6. Expiration sweep deletes object & marks expired while keeping Task intact
	require.NoError(t, model.DB.Model(&model.StudioWork{}).Where("id = ?", work2.ID).Update("expires_at", now-10).Error)
	cleaned := service.SweepExpiredStudioArchivesNow(context.Background())
	require.Equal(t, 1, cleaned)
	require.Equal(t, http.StatusGone, doReq("GET", "/api/studio/works/"+reqID2+"/content", nil).Code)
	_, taskStillExists, err := model.GetByOnlyTaskId(taskID2)
	require.NoError(t, err)
	require.True(t, taskStillExists, "expiring archive must never delete billing task")

	// 7. Soft delete hides work & deletes stored file while preserving DB idempotency & task records
	delResp := doReq("DELETE", "/api/studio/works/"+reqID, nil)
	require.Equal(t, 200, delResp.Code, delResp.Body.String())
	require.Equal(t, http.StatusNotFound, doReq("GET", "/api/studio/works/"+reqID+"/content", nil).Code)
	require.NotContains(t, doReq("GET", "/api/studio/works", nil).Body.String(), reqID)
	// Verify object file removed asynchronously
	require.Eventually(t, func() bool {
		_, openErr := st.Open(context.Background(), updated.ObjectKey, "")
		return openErr == storage.ErrNotFound
	}, 3*time.Second, 20*time.Millisecond)
	// Verify DB row & billing Task preserved
	w1Row, ok, _ := model.GetStudioWorkByID(work.ID)
	require.True(t, ok)
	require.Greater(t, w1Row.HiddenAt, int64(0))
	_, task1StillExists, _ := model.GetByOnlyTaskId(taskID)
	require.True(t, task1StillExists)
}

func TestStudioArchiveRealFFmpegCoverExtraction(t *testing.T) {
	// Only run real ffmpeg cover verification when both sample video and local ffmpeg exist.
	sampleVideo := `E:\code\java\APIToken\public\videos\studio\thumb-crystal-tvc.mp4`
	ffmpegPath := `C:\Python\3.13\Lib\site-packages\imageio_ffmpeg\binaries\ffmpeg-win-x86_64-v9.0.2.exe`
	if _, err := os.Stat(sampleVideo); err != nil {
		t.Skip("local sample video not present")
	}
	if _, err := os.Stat(ffmpegPath); err != nil {
		t.Skip("local ffmpeg binary not present")
	}
	rawVideo, err := os.ReadFile(sampleVideo)
	require.NoError(t, err)

	setupGuestTrialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.StudioWork{}, &model.Task{}))
	redisOld := common.RedisEnabled
	common.RedisEnabled = false
	memOld := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled = redisOld
		common.MemoryCacheEnabled = memOld
		service.ConfigureStudioArchiver(nil, storage.Config{})
	})
	service.InitHttpClient()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(rawVideo)
	}))
	defer upstream.Close()

	ch := model.Channel{Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled, Name: "ff-ch", BaseURL: &upstream.URL, Key: "k", Group: "default", Models: "minimax-h3-1080p"}
	require.NoError(t, model.DB.Create(&ch).Error)
	u := model.User{Username: "ff_user", AffCode: "ffu", Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(&u).Error)

	localDir := t.TempDir()
	st, err := storage.NewLocalStorage(localDir)
	require.NoError(t, err)
	service.ConfigureStudioArchiver(st, storage.Config{
		Driver: "local", LocalDir: localDir, WriteEnabled: true, ReadEnabled: true, RetentionDays: 30, FFmpegPath: ffmpegPath,
	})

	now := time.Now().Unix()
	tid := "task_ff_001"
	rid := "33333333-4444-5555-6666-777777777777"
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: tid, UserId: u.Id, ChannelId: ch.Id, Status: model.TaskStatusSuccess, Progress: "100%", FinishTime: now,
		PrivateData: model.TaskPrivateData{VideoFetchMode: model.VideoFetchModeProviderContent, UpstreamTaskID: "up_ff"},
	}).Error)
	w := model.StudioWork{
		SubmitterScope: "u:ff", RequestID: rid, RequestHash: "hff", UserID: u.Id, SubmitStatus: "accepted",
		TaskID: &tid, Mode: "t2v", Model: "minimax-h3-1080p", Prompt: "hanfu rain", AspectRatio: "9:16", Duration: 5,
		CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, model.DB.Create(&w).Error)

	require.NoError(t, service.ProcessStudioWorkArchiveNow(context.Background(), w.ID))
	got, ok, err := model.GetStudioWorkByID(w.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, model.StudioArchiveReady, got.ArchiveState)
	require.Empty(t, got.ArchiveError)
	require.True(t, strings.HasSuffix(got.CoverObjectKey, "/cover.jpg"))

	// Serve cover via HTTP endpoint and verify valid JPEG header (FFD8FF)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("id", u.Id) }, StudioSession)
	router.GET("/api/studio/works/:id/cover", StudioWorkCover)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/studio/works/"+rid+"/cover", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	require.True(t, len(rec.Body.Bytes()) > 1000 && rec.Body.Bytes()[0] == 0xFF && rec.Body.Bytes()[1] == 0xD8 && rec.Body.Bytes()[2] == 0xFF)
}
