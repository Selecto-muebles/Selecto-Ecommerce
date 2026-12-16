package catalog

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
)

const MaxVideoBytes = 20 << 20
const MaxVideoSeconds = 60

var ErrVideo = errors.New("El video debe ser MP4 con video H.264 y audio AAC opcional, de hasta 60 segundos y 20 MB")

type mp4Box struct {
	kind string
	data []byte
}

// Read only bounded ISO BMFF boxes. A filename or a MIME supplied by the client
// is not proof of a playable MP4. Encrypted and unsupported codecs are rejected.
func mp4Boxes(data []byte) ([]mp4Box, bool) {
	var boxes []mp4Box
	for len(data) > 0 {
		if len(data) < 8 {
			return nil, false
		}
		size, header := uint64(binary.BigEndian.Uint32(data)), 8
		kind := string(data[4:8])
		if size == 1 {
			if len(data) < 16 {
				return nil, false
			}
			size, header = binary.BigEndian.Uint64(data[8:16]), 16
		} else if size == 0 {
			size = uint64(len(data))
		}
		if size < uint64(header) || size > uint64(len(data)) || len(boxes) >= 4096 {
			return nil, false
		}
		boxes = append(boxes, mp4Box{kind, data[header:int(size)]})
		data = data[int(size):]
	}
	return boxes, true
}

func childBox(data []byte, kind string) ([]byte, bool) {
	boxes, ok := mp4Boxes(data)
	if ok {
		for _, box := range boxes {
			if box.kind == kind {
				return box.data, true
			}
		}
	}
	return nil, false
}

// VideoInfo describes a playable clip.
type VideoInfo struct{ Width, Height, DurationMS int }

// ValidateProductVideo checks a clip that is already in memory.
func ValidateProductVideo(data []byte) error {
	_, err := InspectVideo(bytes.NewReader(data), int64(len(data)), MaxVideoBytes, MaxVideoSeconds)
	return err
}

// InspectVideo reads only the headers and the moov box, so a large clip in the
// bucket can be checked without downloading it.
func InspectVideo(source io.ReaderAt, size, maxBytes int64, maxSeconds uint64) (VideoInfo, error) {
	head := make([]byte, min(size, 512))
	if size <= 0 || size > maxBytes {
		return VideoInfo{}, ErrVideo
	}
	if n, err := source.ReadAt(head, 0); n != len(head) && err != nil {
		return VideoInfo{}, err
	}
	if http.DetectContentType(head) != "video/mp4" {
		return VideoInfo{}, ErrVideo
	}
	moov, err := topLevelMoov(source, size)
	if err != nil {
		return VideoInfo{}, err
	}
	return inspectMoov(moov, maxSeconds)
}

func inspectMoov(moov []byte, maxSeconds uint64) (VideoInfo, error) {
	info := VideoInfo{}
	mvhd, ok := childBox(moov, "mvhd")
	if !ok {
		return info, ErrVideo
	}
	if info.DurationMS, ok = videoDuration(mvhd, maxSeconds); !ok {
		return info, ErrVideo
	}
	tracks, ok := mp4Boxes(moov)
	if !ok {
		return info, ErrVideo
	}
	video := false
	for _, track := range tracks {
		if track.kind != "trak" {
			continue
		}
		mdia, ok := childBox(track.data, "mdia")
		if !ok {
			return info, ErrVideo
		}
		hdlr, ok := childBox(mdia, "hdlr")
		if !ok || len(hdlr) < 12 {
			return info, ErrVideo
		}
		kind := string(hdlr[8:12])
		if kind != "vide" && kind != "soun" {
			continue
		}
		minf, _ := childBox(mdia, "minf")
		stbl, _ := childBox(minf, "stbl")
		stsd, ok := childBox(stbl, "stsd")
		if !ok || len(stsd) < 8 || binary.BigEndian.Uint32(stsd[4:8]) != 1 {
			return info, ErrVideo
		}
		entries, ok := mp4Boxes(stsd[8:])
		if !ok || len(entries) != 1 {
			return info, ErrVideo
		}
		entry := entries[0]
		if kind == "soun" {
			if entry.kind != "mp4a" {
				return info, ErrVideo
			}
			continue
		}
		if (entry.kind != "avc1" && entry.kind != "avc3") || len(entry.data) < 78 {
			return info, ErrVideo
		}
		width, height := binary.BigEndian.Uint16(entry.data[24:26]), binary.BigEndian.Uint16(entry.data[26:28])
		avc, ok := childBox(entry.data[78:], "avcC")
		if width == 0 || height == 0 || width > 4096 || height > 4096 || !ok || len(avc) < 7 || avc[0] != 1 {
			return info, ErrVideo
		}
		video, info.Width, info.Height = true, int(width), int(height)
	}
	if !video {
		return info, ErrVideo
	}
	return info, nil
}

func videoDuration(mvhd []byte, maxSeconds uint64) (int, bool) {
	var scale uint32
	var duration uint64
	if len(mvhd) >= 20 && mvhd[0] == 0 {
		scale, duration = binary.BigEndian.Uint32(mvhd[12:16]), uint64(binary.BigEndian.Uint32(mvhd[16:20]))
	} else if len(mvhd) >= 32 && mvhd[0] == 1 {
		scale, duration = binary.BigEndian.Uint32(mvhd[20:24]), binary.BigEndian.Uint64(mvhd[24:32])
	}
	if scale == 0 || duration == 0 || duration > uint64(scale)*maxSeconds {
		return 0, false
	}
	return int(duration * 1000 / uint64(scale)), true
}
