package media

import (
	"context"
	"errors"
	"fmt"
	"io"
)

const readerChunk = 1 << 20

// Reader reads an object by byte ranges, so playing or validating a video never
// loads the whole file in memory.
type Reader struct {
	ctx            context.Context
	store          ObjectStore
	name           string
	size, position int64
	cache          []byte
	cacheStart     int64
}

func NewReader(ctx context.Context, store ObjectStore, name string, size int64) *Reader {
	return &Reader{ctx: ctx, store: store, name: name, size: size}
}

func (r *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, err := r.ReadAt(p[:min(len(p), readerChunk)], r.position)
	r.position += int64(n)
	if n > 0 {
		return n, nil
	}
	return 0, err
}

func (r *Reader) ReadAt(p []byte, offset int64) (int, error) {
	total := 0
	for total < len(p) {
		at := offset + int64(total)
		if at >= r.size {
			return total, io.EOF
		}
		if at < r.cacheStart || at >= r.cacheStart+int64(len(r.cache)) {
			chunk, err := r.store.ReadRange(r.ctx, r.name, at, min(r.size-at, readerChunk))
			if err != nil {
				return total, err
			}
			if len(chunk) == 0 {
				return total, io.ErrUnexpectedEOF
			}
			r.cache, r.cacheStart = chunk, at
		}
		total += copy(p[total:], r.cache[at-r.cacheStart:])
	}
	return total, nil
}

func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.position
	case io.SeekEnd:
		offset += r.size
	default:
		return 0, fmt.Errorf("invalid seek origin")
	}
	if offset < 0 {
		return 0, errors.New("invalid seek offset")
	}
	r.position = offset
	return offset, nil
}
