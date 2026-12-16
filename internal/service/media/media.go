// Package media holds the rules of the media library: what can be uploaded,
// how it is described and how its bytes are read back.
package media

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxImageBytes   = 15 << 20
	MaxImagePixels  = 16000000
	MaxVideoBytes   = 100 << 20
	MaxVideoSeconds = 180
	MaxTags         = 20
)

var (
	ErrNotFound = errors.New("media asset not found")
	ErrInvalid  = errors.New("invalid media asset")
	ErrInUse    = errors.New("media asset is in use")
	ErrDisabled = errors.New("media storage is not configured")
)

// ObjectStore is the port to the bucket. Objects are never overwritten.
type ObjectStore interface {
	// StartUpload opens a one-file upload session the browser can PUT to.
	StartUpload(ctx context.Context, name, mime string, size int64, origin string) (string, error)
	Size(ctx context.Context, name string) (int64, error)
	Put(ctx context.Context, name, mime string, content []byte) error
	ReadRange(ctx context.Context, name string, offset, length int64) ([]byte, error)
	Delete(ctx context.Context, name string) error
}

type Asset struct {
	ID         int64
	PublicKey  string
	ObjectName string
	Kind       string
	MIME       string
	Status     string
	Filename   string
	Folder     string
	AltText    string
	Tags       []string
	SizeBytes  int64
	Width      int
	Height     int
	DurationMS int
	SHA256     string
	CreatedBy  string
	CreatedAt  time.Time
	UsageCount int
}

// Usage is one place of the store that shows an asset.
type Usage struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Label     string `json:"label"`
	Published bool   `json:"published"`
}

type Filter struct {
	Search, Folder, Tag, Kind string
	FolderSet                 bool
	Limit, Offset             int
}

var extensions = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "video/mp4": ".mp4"}

// NewAsset validates what the browser declares. The bytes are checked again
// once they are in the bucket (see Inspect).
func NewAsset(filename, mime, folder, alt string, tags []string, size int64, actor string) (Asset, error) {
	extension, ok := extensions[mime]
	if !ok {
		return Asset{}, ErrInvalid
	}
	asset := Asset{Kind: "image", MIME: mime, Status: "pending", SizeBytes: size, CreatedBy: actor, Filename: cleanFilename(filename)}
	limit := int64(MaxImageBytes)
	if mime == "video/mp4" {
		asset.Kind, limit = "video", MaxVideoBytes
	}
	if size <= 0 || size > limit || asset.Filename == "" {
		return Asset{}, ErrInvalid
	}
	if err := asset.Describe(folder, alt, tags); err != nil {
		return Asset{}, err
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return Asset{}, err
	}
	asset.PublicKey = base64.RawURLEncoding.EncodeToString(random)
	asset.ObjectName = "originals/" + asset.PublicKey + extension
	return asset, nil
}

// Describe sets the editable fields.
func (asset *Asset) Describe(folder, alt string, tags []string) error {
	folder, alt = strings.TrimSpace(folder), strings.TrimSpace(alt)
	if utf8.RuneCountInString(folder) > 80 || utf8.RuneCountInString(alt) > 180 {
		return ErrInvalid
	}
	seen, clean := map[string]bool{}, []string{}
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || seen[tag] {
			continue
		}
		if utf8.RuneCountInString(tag) > 40 {
			return ErrInvalid
		}
		seen[tag] = true
		clean = append(clean, tag)
	}
	if len(clean) > MaxTags {
		return ErrInvalid
	}
	asset.Folder, asset.AltText, asset.Tags = folder, alt, clean
	return nil
}

func cleanFilename(name string) string {
	name = strings.TrimSpace(name)
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, name)
	if runes := []rune(name); len(runes) > 180 {
		name = string(runes[:180])
	}
	return name
}
