package handlers

import (
	postgresrepo "Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/service/media"

	"github.com/gin-gonic/gin"
)

// storeInLibrary keeps a file received by an existing upload form, so it can be
// reused later from any screen.
func storeInLibrary(c *gin.Context, library postgresrepo.MediaRepository, content []byte, filename, mime, folder, alt string) (media.Asset, error) {
	asset, err := media.DescribeBytes(filename, mime, folder, alt, content, adminActor(c))
	if err != nil {
		return asset, err
	}
	return library.StoreBytes(c, asset, content)
}
