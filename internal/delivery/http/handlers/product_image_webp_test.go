package handlers

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"net/http/httptest"
	"strconv"
	"testing"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"
	"github.com/gen2brain/webp"
	"github.com/gin-gonic/gin"
)

// f=webp serves the same rendition as WebP: a different URL (so the CDN keeps
// each format apart), its own ETag, and fewer bytes than the JPEG one.
func TestProductImageWebPRendition(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	var productID, imageID int
	if err := pool.QueryRow(ctx, "INSERT INTO products(name,price,stock) VALUES('WebP rendition test',100,7) RETURNING id").Scan(&productID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM products WHERE id=$1", productID) })
	source := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1600; x++ {
			source.SetRGBA(x, y, color.RGBA{uint8(x / 7), uint8(y / 5), uint8((x + y) / 11), 255})
		}
	}
	var original bytes.Buffer
	if err := jpeg.Encode(&original, source, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO product_images(product_id,mime_type,alt_text,content,size_bytes) VALUES($1,'image/jpeg','Foto',$2,$3) RETURNING id", productID, original.Bytes(), original.Len()).Scan(&imageID); err != nil {
		t.Fatal(err)
	}
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: utils.EncodeID(imageID)}}
		c.Request = httptest.NewRequest("GET", "/product-images/"+utils.EncodeID(imageID)+query, nil)
		ProductImageHandler(&database.DB{Pool: pool})(c)
		c.Writer.WriteHeaderNow()
		return w
	}
	for _, width := range []int{240, 640, 1280} {
		jpg := get("?w=" + strconv.Itoa(width))
		wp := get("?w=" + strconv.Itoa(width) + "&f=webp")
		if jpg.Code != 200 || wp.Code != 200 {
			t.Fatalf("width %d: jpeg=%d webp=%d %s", width, jpg.Code, wp.Code, wp.Body.String())
		}
		if got := wp.Header().Get("Content-Type"); got != "image/webp" {
			t.Fatalf("width %d: Content-Type=%q", width, got)
		}
		cfg, err := webp.DecodeConfig(bytes.NewReader(wp.Body.Bytes()))
		if err != nil || cfg.Width != width {
			t.Fatalf("width %d: webp config %+v %v", width, cfg, err)
		}
		if wp.Body.Len() >= jpg.Body.Len() {
			t.Fatalf("width %d: webp %d bytes, jpeg %d", width, wp.Body.Len(), jpg.Body.Len())
		}
		if wp.Header().Get("ETag") == jpg.Header().Get("ETag") || wp.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
			t.Fatalf("width %d: headers %v", width, wp.Header())
		}
		t.Logf("width=%d jpeg=%d webp=%d", width, jpg.Body.Len(), wp.Body.Len())
	}
	if w := get("?f=webp"); w.Code != 400 {
		t.Fatalf("f=webp without width = %d, want 400", w.Code)
	}
	if w := get("?w=640&f=avif"); w.Code != 400 {
		t.Fatalf("unknown format = %d, want 400", w.Code)
	}
}
