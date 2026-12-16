package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	"Selecto-Ecommerce/internal/service/catalog"

	_ "github.com/gen2brain/webp"
)

// Inspect reads the uploaded object and fills its real dimensions. A MIME type
// or a size declared by the browser is never trusted.
func Inspect(ctx context.Context, store ObjectStore, asset *Asset) error {
	size, err := store.Size(ctx, asset.ObjectName)
	if err != nil {
		return err
	}
	if size != asset.SizeBytes {
		return ErrInvalid
	}
	reader := NewReader(ctx, store, asset.ObjectName, size)
	if asset.Kind == "video" {
		info, err := catalog.InspectVideo(reader, size, MaxVideoBytes, MaxVideoSeconds)
		if err != nil {
			return ErrInvalid
		}
		asset.Width, asset.Height, asset.DurationMS = info.Width, info.Height, info.DurationMS
		digest := sha256.New()
		if _, err := io.Copy(digest, reader); err != nil {
			return err
		}
		asset.SHA256 = hex.EncodeToString(digest.Sum(nil))
		return nil
	}
	content, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	return InspectImage(asset, content)
}

// InspectImage checks image bytes that are already in memory.
func InspectImage(asset *Asset, content []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || "image/"+format != asset.MIME || http.DetectContentType(content) != asset.MIME ||
		config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > MaxImagePixels {
		return ErrInvalid
	}
	digest := sha256.Sum256(content)
	asset.Width, asset.Height, asset.SHA256 = config.Width, config.Height, hex.EncodeToString(digest[:])
	return nil
}

// DescribeBytes builds a ready-to-store asset from a file already in memory.
func DescribeBytes(filename, mime, folder, alt string, content []byte, actor string) (Asset, error) {
	if filename == "" {
		filename = "archivo" + extensions[mime]
	}
	asset, err := NewAsset(filename, mime, folder, alt, nil, int64(len(content)), actor)
	if err != nil {
		return asset, err
	}
	if asset.Kind == "image" {
		err := InspectImage(&asset, content)
		return asset, err
	}
	info, err := catalog.InspectVideo(bytes.NewReader(content), asset.SizeBytes, MaxVideoBytes, MaxVideoSeconds)
	if err != nil {
		return asset, ErrInvalid
	}
	digest := sha256.Sum256(content)
	asset.Width, asset.Height, asset.DurationMS, asset.SHA256 = info.Width, info.Height, info.DurationMS, hex.EncodeToString(digest[:])
	return asset, nil
}
