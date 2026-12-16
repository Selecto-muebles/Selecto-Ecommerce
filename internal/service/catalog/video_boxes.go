package catalog

import (
	"encoding/binary"
	"io"
)

// maxMoovBytes bounds the index of a clip; a three-minute video needs far less.
const maxMoovBytes = 8 << 20

// topLevelMoov walks the top-level boxes by their headers and returns the moov
// box. It requires non-empty media data, as the in-memory check always did.
func topLevelMoov(source io.ReaderAt, size int64) ([]byte, error) {
	var moov []byte
	media := false
	header := make([]byte, 16)
	for offset, boxes := int64(0), 0; offset < size; boxes++ {
		if size-offset < 8 || boxes >= 4096 {
			return nil, ErrVideo
		}
		length := min(size-offset, 16)
		if n, err := source.ReadAt(header[:length], offset); int64(n) != length {
			return nil, err
		}
		boxSize, headerSize := uint64(binary.BigEndian.Uint32(header)), uint64(8)
		switch boxSize {
		case 0:
			boxSize = uint64(size - offset)
		case 1:
			if length < 16 {
				return nil, ErrVideo
			}
			boxSize, headerSize = binary.BigEndian.Uint64(header[8:16]), 16
		}
		if boxSize < headerSize || boxSize > uint64(size-offset) {
			return nil, ErrVideo
		}
		content := int64(boxSize - headerSize)
		switch string(header[4:8]) {
		case "mdat":
			media = media || content > 0
		case "moov":
			if moov == nil {
				if content == 0 || content > maxMoovBytes {
					return nil, ErrVideo
				}
				moov = make([]byte, content)
				if n, err := source.ReadAt(moov, offset+int64(headerSize)); int64(n) != content {
					return nil, err
				}
			}
		}
		offset += int64(boxSize)
	}
	if moov == nil || !media {
		return nil, ErrVideo
	}
	return moov, nil
}
