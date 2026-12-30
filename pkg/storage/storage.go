package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

var (
	ErrNotFound     = errors.New("storage object not found")
	ErrInvalidRange = errors.New("invalid byte range")
	ErrInvalidKey   = errors.New("invalid storage object key")
)

const (
	DefaultRetentionDays   = 30
	DefaultMaxArchiveBytes = int64(500) * 1024 * 1024 // 500 MB
)

// ReadResult streams an object (or a single byte range) to callers.
type ReadResult struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	TotalSize     int64
	Start         int64
	End           int64
	Partial       bool
	ETag          string
}

// Storage abstracts private object storage for studio archives (Local / S3v4).
type Storage interface {
	Name() string
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	Open(ctx context.Context, key string, rangeHeader string) (*ReadResult, error)
	Delete(ctx context.Context, key string) error
}

// Config captures runtime studio archive storage settings from environment variables.
type Config struct {
	Driver          string // "", "local", "s3"
	LocalDir        string
	S3Endpoint      string
	S3Region        string
	S3Bucket        string
	S3AccessKey     string
	S3SecretKey     string
	S3SessionToken  string
	S3PathStyle     bool
	S3Prefix        string
	WriteEnabled    bool
	ReadEnabled     bool
	RetentionDays   int
	MaxArchiveBytes int64
	FFmpegPath      string
}

// ConfigFromEnv builds storage settings from environment variables.
// When STUDIO_STORAGE_DRIVER is empty, archiving stays disabled and playback
// transparently falls back to upstream proxy streaming.
func ConfigFromEnv() Config {
	driver := strings.ToLower(strings.TrimSpace(os.Getenv("STUDIO_STORAGE_DRIVER")))
	retentionDays := DefaultRetentionDays
	if raw := strings.TrimSpace(os.Getenv("STUDIO_WORK_RETENTION_DAYS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			retentionDays = n
		}
	}
	maxBytes := DefaultMaxArchiveBytes
	if raw := strings.TrimSpace(os.Getenv("STUDIO_ARCHIVE_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			maxBytes = n
		}
	}
	enabledByDefault := driver != ""
	writeEnabled := parseBoolEnv("STUDIO_ARCHIVE_WRITE_ENABLED", enabledByDefault)
	readEnabled := parseBoolEnv("STUDIO_ARCHIVE_READ_ENABLED", enabledByDefault)

	return Config{
		Driver:          driver,
		LocalDir:        strings.TrimSpace(os.Getenv("STUDIO_STORAGE_LOCAL_DIR")),
		S3Endpoint:      strings.TrimSpace(os.Getenv("STUDIO_S3_ENDPOINT")),
		S3Region:        strings.TrimSpace(os.Getenv("STUDIO_S3_REGION")),
		S3Bucket:        strings.TrimSpace(os.Getenv("STUDIO_S3_BUCKET")),
		S3AccessKey:     strings.TrimSpace(os.Getenv("STUDIO_S3_ACCESS_KEY")),
		S3SecretKey:     strings.TrimSpace(os.Getenv("STUDIO_S3_SECRET_KEY")),
		S3SessionToken:  strings.TrimSpace(os.Getenv("STUDIO_S3_SESSION_TOKEN")),
		S3PathStyle:     parseBoolEnv("STUDIO_S3_PATH_STYLE", false),
		S3Prefix:        strings.Trim(strings.TrimSpace(os.Getenv("STUDIO_S3_PREFIX")), "/"),
		WriteEnabled:    writeEnabled,
		ReadEnabled:     readEnabled,
		RetentionDays:   retentionDays,
		MaxArchiveBytes: maxBytes,
		FFmpegPath:      strings.TrimSpace(os.Getenv("STUDIO_FFMPEG_PATH")),
	}
}

func parseBoolEnv(key string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// NewFromConfig constructs the configured Storage driver, or nil when disabled.
func NewFromConfig(cfg Config) (Storage, error) {
	switch cfg.Driver {
	case "", "none", "off", "disabled":
		return nil, nil
	case "local":
		return NewLocalStorage(cfg.LocalDir)
	case "s3":
		return NewS3Storage(S3Config{
			Endpoint:     cfg.S3Endpoint,
			Region:       cfg.S3Region,
			Bucket:       cfg.S3Bucket,
			AccessKey:    cfg.S3AccessKey,
			SecretKey:    cfg.S3SecretKey,
			SessionToken: cfg.S3SessionToken,
			PathStyle:    cfg.S3PathStyle,
			Prefix:       cfg.S3Prefix,
		})
	default:
		return nil, fmt.Errorf("unsupported STUDIO_STORAGE_DRIVER: %s", cfg.Driver)
	}
}

// CleanObjectKey normalizes and validates a slash-separated storage key against path traversal.
func CleanObjectKey(key string) (string, error) {
	key = strings.TrimSpace(strings.ReplaceAll(key, "\\", "/"))
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\x00") {
		return "", ErrInvalidKey
	}
	cleaned := path.Clean(key)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", ErrInvalidKey
	}
	return cleaned, nil
}

// ParseSingleByteRange parses an HTTP Range header (e.g. "bytes=0-1023", "bytes=100-", "bytes=-500").
// Multi-range headers fall back to full content (ok=false, err=nil) per standard video playback behavior.
func ParseSingleByteRange(header string, totalSize int64) (start, end int64, ok bool, err error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, totalSize - 1, false, nil
	}
	if totalSize <= 0 {
		return 0, 0, false, ErrInvalidRange
	}
	if !strings.HasPrefix(strings.ToLower(header), "bytes=") {
		return 0, 0, false, ErrInvalidRange
	}
	spec := strings.TrimSpace(header[len("bytes="):])
	if spec == "" || strings.Contains(spec, ",") {
		return 0, totalSize - 1, false, nil
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, false, ErrInvalidRange
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])
	if startStr == "" && endStr == "" {
		return 0, 0, false, ErrInvalidRange
	}

	if startStr == "" {
		// Suffix byte range: bytes=-N
		suffix, pErr := strconv.ParseInt(endStr, 10, 64)
		if pErr != nil || suffix <= 0 {
			return 0, 0, false, ErrInvalidRange
		}
		if suffix >= totalSize {
			return 0, totalSize - 1, true, nil
		}
		return totalSize - suffix, totalSize - 1, true, nil
	}

	start, pErr := strconv.ParseInt(startStr, 10, 64)
	if pErr != nil || start < 0 || start >= totalSize {
		return 0, 0, false, ErrInvalidRange
	}
	if endStr == "" {
		return start, totalSize - 1, true, nil
	}
	end, pErr = strconv.ParseInt(endStr, 10, 64)
	if pErr != nil || end < start {
		return 0, 0, false, ErrInvalidRange
	}
	if end >= totalSize {
		end = totalSize - 1
	}
	return start, end, true, nil
}
