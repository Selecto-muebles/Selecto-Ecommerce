package handlers

import (
	"errors"
	"net/http"

	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/catalog"
	"Selecto-Ecommerce/internal/service/editorial"
	"Selecto-Ecommerce/internal/service/media"

	"github.com/gin-gonic/gin"
)

// useLibraryInCarousel resolves the files chosen in the library and moves any
// directly uploaded one into it, so a slide only stores references.
func useLibraryInCarousel(c *gin.Context, library postgresrepo.MediaRepository, in *editorial.Input, img *editorial.Image) (*editorial.Image, error) {
	pick := func(raw, kind string, uploaded []byte) (editorial.Asset, error) {
		if raw == "" && len(uploaded) == 0 {
			return editorial.Asset{}, nil
		}
		if raw != "" && len(uploaded) > 0 {
			return editorial.Asset{}, editorial.ErrInvalid
		}
		var asset media.Asset
		var err error
		if raw != "" {
			asset, err = assetByPublicID(c, library, raw)
		} else {
			asset, err = storeInLibrary(c, library, uploaded, "", http.DetectContentType(uploaded), "Carruseles", in.AltText)
		}
		if errors.Is(err, media.ErrInvalid) || errors.Is(err, media.ErrNotFound) || (err == nil && (asset.Kind != kind || asset.Status != "ready")) {
			return editorial.Asset{}, editorial.ErrInvalid
		}
		return editorial.Asset{ID: asset.ID, MIME: asset.MIME}, err
	}
	if img == nil {
		img = &editorial.Image{}
	}
	if len(img.Content) > editorial.MaxImageBytes || (len(img.Video) > 0 && (in.RemoveVideo || catalog.ValidateProductVideo(img.Video) != nil)) {
		return nil, editorial.ErrInvalid
	}
	var err error
	if in.ImageAsset, err = pick(in.ImageAssetID, "image", img.Content); err != nil {
		return nil, err
	}
	if in.VideoAsset, err = pick(in.VideoAssetID, "video", img.Video); err != nil {
		return nil, err
	}
	return nil, nil
}
