package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const unsignedPayloadHash = "UNSIGNED-PAYLOAD"

// S3Config configures any S3v4-compatible object store (OSS, COS, TOS, MinIO, AWS S3).
type S3Config struct {
	Endpoint     string
	Region       string
	Bucket       string
	AccessKey    string
	SecretKey    string
	SessionToken string
	PathStyle    bool
	Prefix       string
	HTTPClient   *http.Client
}

// S3Storage implements Storage over standard HTTP with AWS SigV4 signing,
// avoiding heavy cloud SDK dependencies while remaining compatible with major S3 providers.
type S3Storage struct {
	endpoint   *url.URL
	region     string
	bucket     string
	creds      aws.Credentials
	pathStyle  bool
	prefix     string
	signer     *v4.Signer
	httpClient *http.Client
}

func NewS3Storage(cfg S3Config) (*S3Storage, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	bucket := strings.TrimSpace(cfg.Bucket)
	accessKey := strings.TrimSpace(cfg.AccessKey)
	secretKey := strings.TrimSpace(cfg.SecretKey)
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		return nil, errors.New("STUDIO_S3_ENDPOINT, STUDIO_S3_BUCKET, STUDIO_S3_ACCESS_KEY and STUDIO_S3_SECRET_KEY are required for s3 storage driver")
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}
	parsed, err := url.Parse(strings.TrimRight(endpoint, "/"))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid STUDIO_S3_ENDPOINT: %s", cfg.Endpoint)
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 10 * time.Minute,
		}
	}
	return &S3Storage{
		endpoint: parsed,
		region:   region,
		bucket:   bucket,
		creds: aws.Credentials{
			AccessKeyID:     accessKey,
			SecretAccessKey: secretKey,
			SessionToken:    strings.TrimSpace(cfg.SessionToken),
		},
		pathStyle:  cfg.PathStyle,
		prefix:     strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
		signer:     v4.NewSigner(),
		httpClient: client,
	}, nil
}

func (s *S3Storage) Name() string {
	return "s3"
}

func (s *S3Storage) objectURL(key string) (string, error) {
	cleaned, err := CleanObjectKey(key)
	if err != nil {
		return "", err
	}
	fullKey := cleaned
	if s.prefix != "" {
		fullKey = s.prefix + "/" + cleaned
	}
	parts := strings.Split(fullKey, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	escapedKey := strings.Join(parts, "/")

	u := *s.endpoint
	basePath := strings.TrimRight(u.Path, "/")
	if s.pathStyle {
		u.Path = basePath + "/" + url.PathEscape(s.bucket) + "/" + escapedKey
		u.RawPath = u.Path
	} else {
		u.Host = s.bucket + "." + u.Host
		u.Path = basePath + "/" + escapedKey
		u.RawPath = u.Path
	}
	return u.String(), nil
}

func (s *S3Storage) signRequest(ctx context.Context, req *http.Request) error {
	req.Header.Set("X-Amz-Content-Sha256", unsignedPayloadHash)
	return s.signer.SignHTTP(ctx, s.creds, req, unsignedPayloadHash, "s3", s.region, time.Now().UTC())
}

func (s *S3Storage) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	rawURL, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, r)
	if err != nil {
		return err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if contentType == "" {
		contentType = detectContentTypeByExt(key)
	}
	req.Header.Set("Content-Type", contentType)
	if err := s.signRequest(ctx, req); err != nil {
		return fmt.Errorf("sign s3 put: %w", err)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("s3 put request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("s3 put returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (s *S3Storage) Open(ctx context.Context, key string, rangeHeader string) (*ReadResult, error) {
	rawURL, err := s.objectURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if trimmedRange := strings.TrimSpace(rangeHeader); trimmedRange != "" {
		req.Header.Set("Range", trimmedRange)
	}
	if err := s.signRequest(ctx, req); err != nil {
		return nil, fmt.Errorf("sign s3 get: %w", err)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("s3 get request failed: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, ErrNotFound
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = resp.Body.Close()
		return nil, ErrInvalidRange
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("s3 get returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = detectContentTypeByExt(key)
	}
	res := &ReadResult{
		Body:          resp.Body,
		ContentType:   ct,
		ContentLength: resp.ContentLength,
		TotalSize:     resp.ContentLength,
		Partial:       resp.StatusCode == http.StatusPartialContent,
		ETag:          resp.Header.Get("ETag"),
	}
	if res.Partial {
		if start, end, total, ok := parseContentRangeHeader(resp.Header.Get("Content-Range")); ok {
			res.Start = start
			res.End = end
			res.TotalSize = total
			if res.ContentLength <= 0 {
				res.ContentLength = end - start + 1
			}
		}
	} else if res.TotalSize > 0 {
		res.End = res.TotalSize - 1
	}
	return res, nil
}

func (s *S3Storage) Delete(ctx context.Context, key string) error {
	rawURL, err := s.objectURL(key)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rawURL, nil)
	if err != nil {
		return err
	}
	if err := s.signRequest(ctx, req); err != nil {
		return fmt.Errorf("sign s3 delete: %w", err)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("s3 delete request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("s3 delete returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

// parseContentRangeHeader parses "bytes start-end/total".
func parseContentRangeHeader(raw string) (start, end, total int64, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(raw[len("bytes "):])
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return 0, 0, 0, false
	}
	rangePart := rest[:slash]
	totalPart := rest[slash+1:]
	dash := strings.IndexByte(rangePart, '-')
	if dash <= 0 {
		return 0, 0, 0, false
	}
	var err error
	if start, err = strconv.ParseInt(rangePart[:dash], 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if end, err = strconv.ParseInt(rangePart[dash+1:], 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if total, err = strconv.ParseInt(totalPart, 10, 64); err != nil {
		return 0, 0, 0, false
	}
	return start, end, total, true
}
