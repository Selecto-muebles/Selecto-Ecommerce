package handlers

import (
	"Selecto-Ecommerce/internal/config"
	"bytes"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSEOHeadPreservesAvailabilityMatcherAndNeverReflectsTokens(t *testing.T) {
	for _, path := range []string{"/", "/restablecer-contrasena?token=private-token", "https://attacker.invalid/", "/productos/invalid!"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/seo/head?path="+url.QueryEscape(path), nil)
		SEOHeadHandler(nil, &config.Config{StorefrontURL: "https://selectosport.com"})(c)
		if rec.Code != 200 {
			t.Fatalf("path %q status %d", path, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "private-token") || strings.Contains(body, "attacker.invalid") {
			t.Fatal("untrusted URL or token reflected")
		}
		if path == "/" && !strings.Contains(body, "<title>Equipamiento Deportivo | Selecto</title>") {
			t.Fatal("availability matcher changed")
		}
		if path != "/" && !strings.Contains(body, `content="noindex,nofollow"`) {
			t.Fatal("private/invalid path became indexable")
		}
	}
}

func TestSEODescriptionHasBoundedReadableUnicode(t *testing.T) {
	if len([]rune(seoSummary(strings.Repeat("á", 200)))) > 170 {
		t.Fatal("description exceeds budget")
	}
	if seoSummary("  Uno \n dos ") != "Uno dos" {
		t.Fatal("whitespace was not normalized")
	}
}

func TestGalleryPreloadMatchesTheStorefrontGallery(t *testing.T) {
	head := &seoHead{}
	setGalleryPreload(head, "1MRBE9")
	wantSrcSet := "/api/product-images/1MRBE9?w=240&f=webp 240w, /api/product-images/1MRBE9?w=640&f=webp 640w, /api/product-images/1MRBE9?w=1280&f=webp 1280w, /api/product-images/1MRBE9?w=1920&f=webp 1920w"
	if head.PreloadHref != "/api/product-images/1MRBE9?w=1280&f=webp" || head.PreloadSrcSet != wantSrcSet || head.PreloadSizes != gallerySizes {
		t.Fatalf("preload = %+v", head)
	}
	var out bytes.Buffer
	head.Title, head.Robots, head.Type = "Paralelas", "index,follow", "product"
	if err := seoHeadTemplate.Execute(&out, head); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `<link rel="preload" as="image" href="/api/product-images/1MRBE9?w=1280&amp;f=webp" imagesrcset="`+strings.ReplaceAll(wantSrcSet, "&", "&amp;")+`" imagesizes="`+gallerySizes+`" fetchpriority="high">`) {
		t.Fatalf("head does not preload the gallery photo:\n%s", out.String())
	}
}

func TestSEOInfoPagesAreIndexableAndListedOnce(t *testing.T) {
	if len(seoInfoPagePaths) != len(seoInfoPages) {
		t.Fatal("sitemap paths and SEO pages diverged")
	}
	for _, path := range seoInfoPagePaths {
		if _, ok := seoInfoPages[path]; !ok {
			t.Fatalf("%s is in the sitemap but has no SEO head", path)
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", "/seo/head?path="+url.QueryEscape(path), nil)
		SEOHeadHandler(nil, &config.Config{StorefrontURL: "https://selectosport.com"})(c)
		body := rec.Body.String()
		if rec.Code != 200 || strings.Contains(body, "noindex") {
			t.Fatalf("%s: status %d, body %s", path, rec.Code, body)
		}
		if !strings.Contains(body, `href="https://selectosport.com`+path+`"`) {
			t.Fatalf("%s: canonical missing: %s", path, body)
		}
	}
}
