package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// LocalStorage stores studio media files on local disk with atomic writes and HTTP Range reads.
type LocalStorage struct {
	root string
}

func NewLocalStorage(root string) (*LocalStorage, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("STUDIO_STORAGE_LOCAL_DIR is required for local storage driver")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve local storage dir: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create local storage dir: %w", err)
	}
	return &LocalStorage{root: absRoot}, nil
}

func (l *LocalStorage) Name() string {
	return "local"
}

func (l *LocalStorage) resolvePath(key string) (string, error) {
	cleaned, err := CleanObjectKey(key)
	if err != nil {
		return "", err
	}
	full := filepath.Join(l.root, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(l.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrInvalidKey
	}
	return full, nil
}

func (l *LocalStorage) Put(ctx context.Context, key string, r io.Reader, _ int64, _ string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := l.resolvePath(key)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir local object dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".studio-put-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp object file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := copyWithContext(ctx, tmp, r); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write local object: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close local object: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		// Windows os.Rename may fail if destination already exists; replace cleanly.
		_ = os.Remove(target)
		if err2 := os.Rename(tmpName, target); err2 != nil {
			return fmt.Errorf("commit local object: %w", err2)
		}
	}
	cleanup = false
	return nil
}

func (l *LocalStorage) Open(ctx context.Context, key string, rangeHeader string) (*ReadResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := l.resolvePath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		return nil, ErrNotFound
	}
	total := info.Size()
	contentType := detectContentTypeByExt(target)

	start, end, partial, rErr := ParseSingleByteRange(rangeHeader, total)
	if rErr != nil {
		_ = f.Close()
		return nil, rErr
	}
	if partial {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, err
		}
		length := end - start + 1
		return &ReadResult{
			Body:          &limitedReadCloser{r: io.LimitReader(f, length), c: f},
			ContentType:   contentType,
			ContentLength: length,
			TotalSize:     total,
			Start:         start,
			End:           end,
			Partial:       true,
		}, nil
	}

	return &ReadResult{
		Body:          f,
		ContentType:   contentType,
		ContentLength: total,
		TotalSize:     total,
		Start:         0,
		End:           max(total-1, 0),
		Partial:       false,
	}, nil
}

func (l *LocalStorage) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := l.resolvePath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type limitedReadCloser struct {
	r io.Reader
	c io.Closer
}

func (l *limitedReadCloser) Read(p []byte) (int, error) {
	return l.r.Read(p)
}

func (l *limitedReadCloser) Close() error {
	return l.c.Close()
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, er := src.Read(buf)
		if nr > 0 {
			nw, ew := dst.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
			}
			if ew != nil {
				return written, ew
			}
			if nr != nw {
				return written, io.ErrShortWrite
			}
		}
		if er != nil {
			if er == io.EOF {
				return written, nil
			}
			return written, er
		}
	}
}

func detectContentTypeByExt(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	default:
		if ct := mime.TypeByExtension(filepath.Ext(filename)); ct != "" {
			return ct
		}
		return "application/octet-stream"
	}
}
