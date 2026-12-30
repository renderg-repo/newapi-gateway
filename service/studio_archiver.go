package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/storage"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	studioArchiveWorkerCount  = 2
	studioArchiveQueueSize    = 256
	studioArchiveStaleSeconds = 600 // 10 minutes crash recovery window
	studioArchiveSweepEvery   = 60 * time.Second
	studioArchiveExpireEvery  = 15 * time.Minute
)

var (
	studioArchiveMu      sync.RWMutex
	studioArchiveStore   storage.Storage
	studioArchiveCfg     storage.Config
	studioArchiveQueue   = make(chan int, studioArchiveQueueSize)
	studioArchiveStarted atomic.Bool
)

// InitStudioArchiverFromEnv initializes the archive storage driver from environment variables.
// Unconfigured storage keeps archiving disabled without breaking startup.
func InitStudioArchiverFromEnv() {
	cfg := storage.ConfigFromEnv()
	st, err := storage.NewFromConfig(cfg)
	if err != nil {
		common.SysError(fmt.Sprintf("studio archiver storage init failed (falling back to upstream proxy): %v", err))
		studioArchiveMu.Lock()
		studioArchiveStore = nil
		studioArchiveCfg = cfg
		studioArchiveMu.Unlock()
		return
	}
	studioArchiveMu.Lock()
	studioArchiveStore = st
	studioArchiveCfg = cfg
	studioArchiveMu.Unlock()
	if st != nil {
		common.SysLog(fmt.Sprintf("studio archiver initialized: driver=%s write=%v read=%v retention=%dd",
			st.Name(), cfg.WriteEnabled, cfg.ReadEnabled, cfg.RetentionDays))
	}
}

// ConfigureStudioArchiver allows tests or runtime controls to swap storage and read/write switches cleanly.
func ConfigureStudioArchiver(st storage.Storage, cfg storage.Config) {
	if cfg.RetentionDays <= 0 {
		cfg.RetentionDays = storage.DefaultRetentionDays
	}
	if cfg.MaxArchiveBytes <= 0 {
		cfg.MaxArchiveBytes = storage.DefaultMaxArchiveBytes
	}
	studioArchiveMu.Lock()
	studioArchiveStore = st
	studioArchiveCfg = cfg
	studioArchiveMu.Unlock()
}

func getStudioArchiverSnapshot() (storage.Storage, storage.Config) {
	studioArchiveMu.RLock()
	defer studioArchiveMu.RUnlock()
	return studioArchiveStore, studioArchiveCfg
}

// StudioArchiveReadEnabled reports whether archived objects should be served for playback/covers.
func StudioArchiveReadEnabled() bool {
	st, cfg := getStudioArchiverSnapshot()
	return st != nil && cfg.ReadEnabled
}

// StudioArchiveWriteEnabled reports whether new completed works should be archived in background.
func StudioArchiveWriteEnabled() bool {
	st, cfg := getStudioArchiverSnapshot()
	return st != nil && cfg.WriteEnabled
}

// StudioArchiveRetentionDays returns the configured retention period in days.
func StudioArchiveRetentionDays() int {
	_, cfg := getStudioArchiverSnapshot()
	if cfg.RetentionDays <= 0 {
		return storage.DefaultRetentionDays
	}
	return cfg.RetentionDays
}

// OpenStudioArchiveObject opens an archived video or cover from private storage with optional Range support.
func OpenStudioArchiveObject(ctx context.Context, key string, rangeHeader string) (*storage.ReadResult, error) {
	st, cfg := getStudioArchiverSnapshot()
	if st == nil || !cfg.ReadEnabled {
		return nil, storage.ErrNotFound
	}
	return st.Open(ctx, key, rangeHeader)
}

// DeleteStudioArchiveObjectsAsync deletes stored media objects asynchronously after soft-hide.
func DeleteStudioArchiveObjectsAsync(keys ...string) {
	st, _ := getStudioArchiverSnapshot()
	if st == nil {
		return
	}
	cleanKeys := make([]string, 0, len(keys))
	for _, k := range keys {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			cleanKeys = append(cleanKeys, trimmed)
		}
	}
	if len(cleanKeys) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, k := range cleanKeys {
			if err := st.Delete(ctx, k); err != nil {
				common.SysError(fmt.Sprintf("studio archiver failed to delete object %s: %v", k, err))
			}
		}
	}()
}

// EnqueueStudioArchiveByWorkID pushes a work ID to the non-blocking archive worker queue.
func EnqueueStudioArchiveByWorkID(workID int) {
	if workID <= 0 || !StudioArchiveWriteEnabled() {
		return
	}
	select {
	case studioArchiveQueue <- workID:
	default:
		// Queue full; periodic sweep will pick it up from the database.
	}
}

// EnqueueStudioArchiveByTaskID looks up the studio work linked to a completed task and enqueues archiving.
func EnqueueStudioArchiveByTaskID(taskID string) {
	if strings.TrimSpace(taskID) == "" || !StudioArchiveWriteEnabled() {
		return
	}
	work, ok, err := model.GetStudioWorkByTaskID(taskID)
	if err != nil || !ok || work == nil || work.HiddenAt != 0 {
		return
	}
	EnqueueStudioArchiveByWorkID(work.ID)
}

// StartStudioArchiver launches background archive workers, startup catch-up sweep, and expiration cleaner.
func StartStudioArchiver() {
	if !studioArchiveStarted.CompareAndSwap(false, true) {
		return
	}
	for i := 0; i < studioArchiveWorkerCount; i++ {
		go func(workerIdx int) {
			for workID := range studioArchiveQueue {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
				if err := ProcessStudioWorkArchiveNow(ctx, workID); err != nil {
					logger.LogWarn(ctx, fmt.Sprintf("studio archiver worker #%d work %d: %v", workerIdx, workID, err))
				}
				cancel()
			}
		}(i + 1)
	}

	go func() {
		// Brief startup delay so DB and channel caches are ready.
		time.Sleep(3 * time.Second)
		sweepCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		SweepPendingStudioArchivesNow(sweepCtx)
		SweepExpiredStudioArchivesNow(sweepCtx)
		cancel()

		archiveTicker := time.NewTicker(studioArchiveSweepEvery)
		expireTicker := time.NewTicker(studioArchiveExpireEvery)
		defer archiveTicker.Stop()
		defer expireTicker.Stop()

		for {
			select {
			case <-archiveTicker.C:
				ctx, c := context.WithTimeout(context.Background(), 2*time.Minute)
				SweepPendingStudioArchivesNow(ctx)
				c()
			case <-expireTicker.C:
				ctx, c := context.WithTimeout(context.Background(), 2*time.Minute)
				SweepExpiredStudioArchivesNow(ctx)
				c()
			}
		}
	}()
}

// SweepPendingStudioArchivesNow finds completed studio works needing initial archiving,
// crash recovery, or scheduled retry and enqueues them.
func SweepPendingStudioArchivesNow(ctx context.Context) int {
	if !StudioArchiveWriteEnabled() {
		return 0
	}
	now := time.Now().Unix()
	candidates, err := model.ListStudioWorksNeedingArchive(now, now-studioArchiveStaleSeconds, 50)
	if err != nil || len(candidates) == 0 {
		return 0
	}
	enqueued := 0
	for _, w := range candidates {
		if ctx.Err() != nil {
			break
		}
		if w.TaskID == nil || *w.TaskID == "" {
			continue
		}
		task, exists, tErr := model.GetByOnlyTaskId(*w.TaskID)
		if tErr != nil || !exists || task == nil || task.Status != model.TaskStatusSuccess {
			continue
		}
		EnqueueStudioArchiveByWorkID(w.ID)
		enqueued++
	}
	return enqueued
}

// SweepExpiredStudioArchivesNow deletes expired archived objects and marks works expired,
// leaving billing records and tasks untouched.
func SweepExpiredStudioArchivesNow(ctx context.Context) int {
	st, _ := getStudioArchiverSnapshot()
	if st == nil {
		return 0
	}
	now := time.Now().Unix()
	expired, err := model.ListExpiredStudioWorks(now, 50)
	if err != nil || len(expired) == 0 {
		return 0
	}
	cleaned := 0
	for _, w := range expired {
		if ctx.Err() != nil {
			break
		}
		if w.ObjectKey != "" {
			if dErr := st.Delete(ctx, w.ObjectKey); dErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("studio archiver expire delete video %s failed: %v", w.ObjectKey, dErr))
				continue
			}
		}
		if w.CoverObjectKey != "" {
			if dErr := st.Delete(ctx, w.CoverObjectKey); dErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("studio archiver expire delete cover %s failed: %v", w.CoverObjectKey, dErr))
			}
		}
		if won, mErr := model.MarkStudioWorkExpired(w.ID, now); mErr == nil && won {
			cleaned++
		}
	}
	return cleaned
}

// ProcessStudioWorkArchiveNow synchronously archives a single completed studio work.
// Safe to call concurrently (guarded by single-statement CAS in DB) and directly in tests.
func ProcessStudioWorkArchiveNow(ctx context.Context, workID int) error {
	st, cfg := getStudioArchiverSnapshot()
	if st == nil || !cfg.WriteEnabled {
		return nil
	}
	work, ok, err := model.GetStudioWorkByID(workID)
	if err != nil || !ok || work == nil || work.HiddenAt != 0 || work.TaskID == nil || *work.TaskID == "" {
		return err
	}
	task, exists, err := model.GetByOnlyTaskId(*work.TaskID)
	if err != nil || !exists || task == nil || task.Status != model.TaskStatusSuccess {
		return err
	}

	now := time.Now().Unix()
	retentionDays := cfg.RetentionDays
	if retentionDays <= 0 {
		retentionDays = storage.DefaultRetentionDays
	}
	baseTime := task.FinishTime
	if baseTime <= 0 {
		baseTime = work.CreatedAt
	}
	if baseTime <= 0 {
		baseTime = now
	}
	expiresAt := work.ExpiresAt
	if expiresAt <= 0 {
		expiresAt = baseTime + int64(retentionDays)*86400
	}
	// Skip downloading historical tasks whose retention period has already elapsed.
	if work.ObjectKey == "" && expiresAt <= now {
		_, _ = model.MarkStudioWorkExpired(work.ID, now)
		return nil
	}

	won, err := model.ClaimStudioWorkArchive(work.ID, now, now-studioArchiveStaleSeconds)
	if err != nil || !won {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "studio-archive-*")
	if err != nil {
		_ = model.FailStudioWorkArchive(work.ID, "create temp dir failed: "+err.Error(), time.Now().Unix())
		return err
	}
	defer os.RemoveAll(tmpDir)

	tmpVideoPath := filepath.Join(tmpDir, "video.mp4")
	var fileSize int64
	contentType := "video/mp4"
	videoKey := buildStudioObjectKey(work, "video.mp4")
	coverKey := buildStudioObjectKey(work, "cover.jpg")
	needUploadVideo := true

	// If the video object was already archived earlier (e.g. manual cover retry after upstream 410),
	// reuse the private stored copy instead of re-fetching upstream.
	if work.ObjectKey != "" {
		if existing, openErr := st.Open(ctx, work.ObjectKey, ""); openErr == nil {
			n, copyErr := copyStreamToFile(tmpVideoPath, existing.Body, cfg.MaxArchiveBytes)
			_ = existing.Body.Close()
			if copyErr == nil && n > 0 {
				fileSize = n
				videoKey = work.ObjectKey
				needUploadVideo = false
			}
		}
	}

	if needUploadVideo {
		n, ct, dlErr := downloadTaskVideoToFile(ctx, task, tmpVideoPath, cfg.MaxArchiveBytes)
		if dlErr != nil {
			_ = model.FailStudioWorkArchive(work.ID, dlErr.Error(), time.Now().Unix())
			return dlErr
		}
		fileSize = n
		if ct != "" {
			contentType = ct
		}
		f, openErr := os.Open(tmpVideoPath)
		if openErr != nil {
			_ = model.FailStudioWorkArchive(work.ID, "open downloaded video failed: "+openErr.Error(), time.Now().Unix())
			return openErr
		}
		putErr := st.Put(ctx, videoKey, f, fileSize, contentType)
		_ = f.Close()
		if putErr != nil {
			_ = model.FailStudioWorkArchive(work.ID, "upload video failed: "+putErr.Error(), time.Now().Unix())
			return putErr
		}
	}

	// Best-effort cover extraction: failure never blocks video readiness.
	savedCoverKey := ""
	coverWarn := ""
	tmpCoverPath := filepath.Join(tmpDir, "cover.jpg")
	if coverSize, coverErr := extractVideoCoverJPEG(ctx, cfg.FFmpegPath, tmpVideoPath, tmpCoverPath); coverErr != nil {
		coverWarn = "cover_extract_failed: " + coverErr.Error()
	} else if coverSize > 0 {
		cf, cfErr := os.Open(tmpCoverPath)
		if cfErr == nil {
			if putErr := st.Put(ctx, coverKey, cf, coverSize, "image/jpeg"); putErr != nil {
				coverWarn = "cover_upload_failed: " + putErr.Error()
			} else {
				savedCoverKey = coverKey
			}
			_ = cf.Close()
		}
	}

	committed, err := model.CompleteStudioWorkArchive(work.ID, videoKey, savedCoverKey, fileSize, expiresAt, coverWarn)
	if err != nil {
		return err
	}
	if !committed {
		// Work was hidden concurrently while archiving; delete freshly uploaded objects to prevent orphans.
		if needUploadVideo {
			_ = st.Delete(ctx, videoKey)
		}
		if savedCoverKey != "" {
			_ = st.Delete(ctx, savedCoverKey)
		}
	}
	return nil
}

func buildStudioObjectKey(w *model.StudioWork, filename string) string {
	ts := w.CreatedAt
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	t := time.Unix(ts, 0).UTC()
	return fmt.Sprintf("studio/works/%04d/%02d/%s/%s", t.Year(), t.Month(), w.RequestID, filename)
}

func downloadTaskVideoToFile(ctx context.Context, task *model.Task, destPath string, maxBytes int64) (int64, string, error) {
	if maxBytes <= 0 {
		maxBytes = storage.DefaultMaxArchiveBytes
	}
	src, uErr := ResolveUpstreamVideo(ctx, task)
	if uErr != nil {
		return 0, "", errors.New(uErr.Error())
	}
	if src.DataURL != "" {
		raw, mimeType, err := DecodeVideoDataURL(src.DataURL)
		if err != nil {
			return 0, "", fmt.Errorf("decode data url: %w", err)
		}
		if int64(len(raw)) > maxBytes {
			return 0, "", fmt.Errorf("video exceeds max archive size (%d bytes)", maxBytes)
		}
		if err := os.WriteFile(destPath, raw, 0o600); err != nil {
			return 0, "", err
		}
		return int64(len(raw)), mimeType, nil
	}

	// Clone HTTP client with redirect SSRF protection for untrusted DirectURL/ProviderResolve sources
	dlClient := *src.Client
	if dlClient.Timeout == 0 || dlClient.Timeout < 5*time.Minute {
		dlClient.Timeout = 5 * time.Minute
	}
	if !ShouldSkipVideoURLSSRFValidation(src.Mode) {
		fetchSetting := system_setting.GetFetchSetting()
		dlClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return common.ValidateURLWithFetchSetting(
				req.URL.String(),
				fetchSetting.EnableSSRFProtection,
				fetchSetting.AllowPrivateIp,
				fetchSetting.DomainFilterMode,
				fetchSetting.IpFilterMode,
				fetchSetting.DomainList,
				fetchSetting.IpList,
				fetchSetting.AllowedPorts,
				fetchSetting.ApplyIPFilterForDomain,
			)
		}
	}

	resp, err := dlClient.Do(src.Request)
	if err != nil {
		return 0, "", fmt.Errorf("fetch upstream video: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound {
		return 0, "", fmt.Errorf("upstream video expired or missing (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return 0, "", fmt.Errorf("upstream video returned HTTP %d", resp.StatusCode)
	}

	n, err := copyStreamToFile(destPath, resp.Body, maxBytes)
	if err != nil {
		return 0, "", err
	}
	if n == 0 {
		return 0, "", errors.New("upstream returned empty video payload")
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" || strings.HasPrefix(ct, "application/octet-stream") {
		ct = "video/mp4"
	}
	return n, ct, nil
}

func copyStreamToFile(destPath string, src io.Reader, maxBytes int64) (int64, error) {
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	limited := io.LimitReader(src, maxBytes+1)
	n, err := io.Copy(f, limited)
	if err != nil {
		return 0, err
	}
	if n > maxBytes {
		return 0, fmt.Errorf("video exceeds max archive size (%d bytes)", maxBytes)
	}
	return n, nil
}

func extractVideoCoverJPEG(ctx context.Context, configuredFFmpeg, inputPath, outputPath string) (int64, error) {
	ffmpegBin := strings.TrimSpace(configuredFFmpeg)
	if ffmpegBin == "" {
		found, err := exec.LookPath("ffmpeg")
		if err != nil {
			return 0, errors.New("ffmpeg not found")
		}
		ffmpegBin = found
	}

	runAttempt := func(seek string) (int64, error) {
		cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(
			cmdCtx,
			ffmpegBin,
			"-hide_banner", "-loglevel", "error",
			"-ss", seek,
			"-i", inputPath,
			"-frames:v", "1",
			"-vf", "scale='min(720,iw)':-2",
			"-q:v", "4",
			"-y", outputPath,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return 0, errors.New(msg)
		}
		info, statErr := os.Stat(outputPath)
		if statErr != nil || info.Size() == 0 {
			return 0, errors.New("empty cover frame")
		}
		return info.Size(), nil
	}

	if size, err := runAttempt("0.5"); err == nil {
		return size, nil
	}
	return runAttempt("0")
}
