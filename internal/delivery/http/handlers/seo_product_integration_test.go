package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
)

func seoRequest(handler gin.HandlerFunc, target string, params gin.Params) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	c.Params = params
	handler(c)
	return recorder
}

func TestSEOProductImageAndNotFoundSignals(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	db := &database.DB{Pool: pool}
	cfg := &config.Config{StorefrontURL: "https://selectosport.com"}
	var familyID, withImage, withoutImage, hidden, imageID int
	if err := pool.QueryRow(ctx, `INSERT INTO product_families(name,axes) VALUES($1,'["Color"]') RETURNING id`, fmt.Sprintf("SEO familia %d", time.Now().UnixNano())).Scan(&familyID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO products(name,price,stock,active,family_id,variant_values) VALUES('SEO con foto',10,1,TRUE,$1,'{"Color":"Negro"}') RETURNING id`, familyID).Scan(&withImage); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO products(name,price,stock,active,family_id,variant_values) VALUES('SEO sin foto',10,1,TRUE,$1,'{"Color":"Blanco"}') RETURNING id`, familyID).Scan(&withoutImage); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO products(name,price,stock,active) VALUES('SEO oculto',10,1,FALSE) RETURNING id`).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO product_images(product_id,mime_type,alt_text,sort_order,content,size_bytes) VALUES($1,'image/png','foto',0,'\x89'::bytea,1) RETURNING id`, withImage).Scan(&imageID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM product_images WHERE id=$1", imageID)
		_, _ = pool.Exec(ctx, "DELETE FROM products WHERE id=ANY($1)", []int{withImage, withoutImage, hidden})
		_, _ = pool.Exec(ctx, "DELETE FROM product_families WHERE id=$1", familyID)
	})
	wantImage := `<meta property="og:image" content="https://selectosport.com/api/product-images/` + utils.EncodeID(imageID) + `?w=1280">`
	for _, productID := range []int{withImage, withoutImage} {
		rec := seoRequest(SEOHeadHandler(db, cfg), "/seo/head?path="+url.QueryEscape("/productos/"+utils.EncodeID(productID)), nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), wantImage) || rec.Header().Get(SEOStatusHeader) != "" {
			t.Fatalf("product %d head = %d %q, want %s", productID, rec.Code, rec.Body.String(), wantImage)
		}
	}
	for _, path := range []string{"/productos/" + utils.EncodeID(hidden), "/productos/NOEXISTE", "/productos/" + strconv.Itoa(withImage)} {
		rec := seoRequest(SEOHeadHandler(db, cfg), "/seo/head?path="+url.QueryEscape(path), nil)
		if rec.Code != http.StatusOK || rec.Header().Get(SEOStatusHeader) != "not-found" || !strings.Contains(rec.Body.String(), "noindex") {
			t.Fatalf("%s head = %d %v", path, rec.Code, rec.Header())
		}
	}

	exists := SEOProductExistsHandler(db)
	for id, want := range map[string]int{
		utils.EncodeID(withImage):    http.StatusNoContent,
		utils.EncodeID(withoutImage): http.StatusNoContent,
		utils.EncodeID(hidden):       http.StatusForbidden,
		"NOEXISTE":                   http.StatusForbidden,
		strconv.Itoa(withImage):      http.StatusForbidden,
		"..%2F":                      http.StatusForbidden,
	} {
		rec := seoRequest(exists, "/seo/product-exists/"+id, gin.Params{{Key: "id", Value: id}})
		if rec.Code != want || rec.Body.Len() != 0 {
			t.Fatalf("product-exists %s = %d %q, want %d and no body", id, rec.Code, rec.Body.String(), want)
		}
	}
}
