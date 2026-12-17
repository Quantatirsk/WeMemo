package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const copyBufferSize = 256 << 10 // 256 KiB

var (
	tmpSeq        atomic.Uint64
	copyBufPool   = sync.Pool{New: func() any { b := make([]byte, copyBufferSize); return &b }}
)

// WriteFileAtomic writes data to dest via a unique sibling temp file and atomic rename.
func WriteFileAtomic(dest string, data []byte, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d-%d-%d",
		filepath.Base(dest), os.Getpid(), time.Now().UnixNano(), tmpSeq.Add(1)))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// CloneOrCopyAtomic duplicates src to dst, preferring APFS copy-on-write clonefile(2) on macOS
// and falling back to context-aware buffered streaming via an atomic sibling temp file.
func CloneOrCopyAtomic(ctx context.Context, src, dst string, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o600
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d-%d-%d",
		filepath.Base(dst), os.Getpid(), time.Now().UnixNano(), tmpSeq.Add(1)))

	if err := TryCloneFile(src, tmp, mode); err == nil {
		if rerr := os.Rename(tmp, dst); rerr == nil {
			return nil
		}
		_ = os.Remove(tmp)
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}

	bufPtr := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bufPtr)
	buf := *bufPtr
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				_ = out.Close()
				_ = os.Remove(tmp)
				return err
			}
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				_ = out.Close()
				_ = os.Remove(tmp)
				return werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = out.Close()
			_ = os.Remove(tmp)
			return rerr
		}
	}

	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
