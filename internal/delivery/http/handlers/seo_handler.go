package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strings"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/utils"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const seoDescription = "Equipamiento para calistenia, entrenamiento funcional y gimnasios. Explorá el catálogo Selecto."

type seoHead struct {
	Title, Description, Canonical, Image, Robots, Type, Price string
	// PreloadSrcSet and PreloadSizes let the browser start downloading the first
	// gallery photo while the storefront bundle loads. They must match the srcset
	// and sizes of the gallery's first <img> exactly, or the photo downloads twice.
	PreloadHref, PreloadSrcSet, PreloadSizes string
	// PreloadLink is the rendered tag. html/template would treat imagesrcset as a
	// URL and percent-encode its separators, so the tag is built with each value
	// HTML-escaped; every value comes from the server (encoded ID and constants).
	PreloadLink template.HTML
	// NotFound marks a product URL that does not exist or is not published.
	NotFound bool
}

// SEOStatusHeader tells the storefront proxy that the requested product page does
// not exist; the fragment itself is still answered with 200 so SSI keeps working.
const SEOStatusHeader = "X-Selecto-SEO-Status"

var seoHeadTemplate = template.Must(template.New("head").Parse(`<title>{{.Title}} | Selecto</title>
<meta name="description" content="{{.Description}}">
<meta name="robots" content="{{.Robots}}">
<link rel="canonical" href="{{.Canonical}}">
<meta property="og:site_name" content="Selecto">
<meta property="og:title" content="{{.Title}} | Selecto">
<meta property="og:description" content="{{.Description}}">
<meta property="og:url" content="{{.Canonical}}">
<meta property="og:type" content="{{.Type}}">
<meta property="og:image" content="{{.Image}}">
<meta property="og:image:alt" content="{{.Title}}">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:title" content="{{.Title}} | Selecto">
<meta name="twitter:description" content="{{.Description}}">
<meta name="twitter:image" content="{{.Image}}">
{{if .PreloadLink}}{{.PreloadLink}}
{{end}}{{if .Price}}<meta property="product:price:amount" content="{{.Price}}"><meta property="product:price:currency" content="ARS">{{end}}
`))

// Nginx includes this public fragment into the initial HTML. There are no
// external fetches, private fields, auth tokens or User-Agent-specific rendering.
func SEOHeadHandler(db *database.DB, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		base := strings.TrimRight(cfg.StorefrontURL, "/")
		if base == "" {
			base = "http://localhost:18080"
		}
		head := seoHead{Title: "Equipamiento Deportivo", Description: seoDescription, Canonical: base + "/", Image: base + "/logo-selecto.png", Robots: "index,follow", Type: "website"}
		raw := c.Query("path")
		parsed, err := url.ParseRequestURI(raw)
		if err != nil || parsed.IsAbs() || len(raw) > 2048 {
			head.Robots = "noindex,nofollow"
			err = nil
		} else {
			err = resolveSEOHead(c, db, parsed, base, &head)
		}
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		var body bytes.Buffer
		if err := seoHeadTemplate.Execute(&body, head); err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Header("Cache-Control", "no-store")
		if head.NotFound {
			c.Header(SEOStatusHeader, "not-found")
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
	}
}

func resolveSEOHead(c *gin.Context, db *database.DB, page *url.URL, base string, head *seoHead) error {
	path := page.Path
	if strings.HasPrefix(path, "/productos/") {
		publicID := strings.TrimPrefix(path, "/productos/")
		id, err := utils.DecodePublicID(publicID)
		if err != nil || id <= 0 || id > math.MaxInt32 {
			head.Title = "Producto no disponible"
			head.Robots = "noindex,nofollow"
			head.NotFound = true
			return nil
		}
		var imageID, ownImageID int
		// The product's own first photo; a variant without photos borrows the
		// first photo of its family so shared links never fall back to the logo.
		err = db.Pool.QueryRow(c, `SELECT p.name,COALESCE(p.description,''),p.price::text,COALESCE(
		 (SELECT i.id FROM product_images i WHERE i.product_id=p.id ORDER BY i.sort_order,i.id LIMIT 1),
		 (SELECT i.id FROM product_images i JOIN products f ON f.id=i.product_id
		  WHERE p.family_id IS NOT NULL AND f.family_id=p.family_id AND f.active=TRUE AND f.archived_at IS NULL
		  ORDER BY f.id,i.sort_order,i.id LIMIT 1),0),
		 COALESCE((SELECT i.id FROM product_images i WHERE i.product_id=p.id ORDER BY i.sort_order,i.id LIMIT 1),0)
		 FROM products p WHERE p.id=$1 AND p.active=TRUE AND p.archived_at IS NULL`, id).Scan(&head.Title, &head.Description, &head.Price, &imageID, &ownImageID)
		if errors.Is(err, pgx.ErrNoRows) {
			head.Title = "Producto no disponible"
			head.Description = seoDescription
			head.Robots = "noindex,nofollow"
			head.Price = ""
			head.NotFound = true
			return nil
		}
		if err != nil {
			return err
		}
		head.Canonical = base + "/productos/" + url.PathEscape(utils.EncodeID(id))
		head.Type = "product"
		if imageID > 0 {
			// Absolute public URL of a 1280 px JPEG rendition: light enough for
			// WhatsApp and social previews, served by the public image endpoint.
			head.Image = base + "/api/product-images/" + utils.EncodeID(imageID) + "?w=1280"
		}
		if ownImageID > 0 {
			setGalleryPreload(head, utils.EncodeID(ownImageID))
		}
		head.Description = seoSummary(head.Description)
		return nil
	}
	if path == "/" {
		if category := page.Query().Get("category"); category != "" {
			var slug string
			err := db.Pool.QueryRow(c, `SELECT c.name,c.slug FROM categories c WHERE c.active=TRUE AND c.slug=$1
			 AND EXISTS(SELECT 1 FROM products p WHERE p.category_id=c.id AND p.active=TRUE AND p.archived_at IS NULL)`, category).Scan(&head.Title, &slug)
			if errors.Is(err, pgx.ErrNoRows) {
				head.Robots = "noindex,nofollow"
				return nil
			}
			if err != nil {
				return err
			}
			head.Canonical = base + "/?category=" + url.QueryEscape(slug)
			head.Description = "Explorá " + head.Title + " en el catálogo de equipamiento Selecto."
		}
		for _, key := range []string{"q", "stock", "sort", "page"} {
			if page.Query().Get(key) != "" || c.Query(key) != "" {
				head.Robots = "noindex,nofollow"
			}
		}
		return nil
	}
	if page, ok := seoInfoPages[path]; ok {
		head.Title = page.title
		head.Canonical = base + path
		head.Description = page.description
		if head.Description == "" {
			head.Description = page.title + " Selecto. Información para acompañarte antes y después de comprar."
		}
		return nil
	}
	// Account, payment, recovery and unknown URLs never expose query tokens or
	// claim to be indexable commercial content.
	if strings.HasPrefix(path, "/") {
		head.Canonical = base + path
	}
	if strings.Contains(path, "login") {
		head.Title = "Iniciar sesión"
	}
	if strings.Contains(path, "registro") {
		head.Title = "Crear cuenta"
	}
	if strings.Contains(path, "newsletter") {
		head.Title = "Novedades, a tu ritmo"
	}
	head.Robots = "noindex,nofollow"
	return nil
}

// SEOProductExistsHandler answers the storefront nginx auth_request for
// /productos/<id>: 204 when the product exists and is published, 403 otherwise
// (auth_request only understands 2xx, 401 and 403). It reveals nothing else.
// A database failure answers 204 so an outage never turns product pages into 404s.
func SEOProductExistsHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "public, max-age=60")
		id, err := utils.DecodePublicID(c.Param("id"))
		if err != nil || id > math.MaxInt32 {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		var exists bool
		if err := db.Pool.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM products WHERE id=$1 AND active=TRUE AND archived_at IS NULL)`, id).Scan(&exists); err != nil {
			c.Header("Cache-Control", "no-store")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		if !exists {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.AbortWithStatus(http.StatusNoContent)
	}
}

func seoSummary(value string) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) == 0 {
		return seoDescription
	}
	if len(runes) > 170 {
		return string(runes[:167]) + "…"
	}
	return string(runes)
}

// galleryImageWidths and gallerySizes mirror PRODUCT_IMAGE_WIDTHS and
// productImageSizes("gallery") in the storefront (src/features/catalog/services/productAssets.ts).
var galleryImageWidths = []int{240, 640, 1280, 1920}

// galleryImageFormat mirrors the format productImageURL asks for: the preload
// must name the exact URL the gallery requests, or the photo downloads twice.
const galleryImageFormat = "&f=webp"

const gallerySizes = "(max-width: 900px) and (min-resolution: 1.5dppx) calc((100vw - 32px) * 0.55), (max-width: 900px) calc(100vw - 32px), (max-width: 1440px) 52vw, 720px"

func setGalleryPreload(head *seoHead, imageID string) {
	base := "/api/product-images/" + url.PathEscape(imageID) + "?w="
	candidates := make([]string, 0, len(galleryImageWidths))
	for _, width := range galleryImageWidths {
		candidates = append(candidates, fmt.Sprintf("%s%d%s %dw", base, width, galleryImageFormat, width))
	}
	head.PreloadHref = base + "1280" + galleryImageFormat
	head.PreloadSrcSet = strings.Join(candidates, ", ")
	head.PreloadSizes = gallerySizes
	head.PreloadLink = template.HTML(`<link rel="preload" as="image" href="` + html.EscapeString(head.PreloadHref) +
		`" imagesrcset="` + html.EscapeString(head.PreloadSrcSet) + `" imagesizes="` + html.EscapeString(head.PreloadSizes) + `" fetchpriority="high">`)
}

// seoInfoPages are the indexable informational pages of the storefront. The
// storefront nginx map and the sitemap list the same paths; descriptions match
// what each page sets client-side so the first HTML and the SPA agree.
var seoInfoPages = map[string]struct{ title, description string }{
	"/contacto":                 {title: "Contacto"},
	"/ayuda":                    {title: "Ayuda para tu compra"},
	"/entregas":                 {title: "Entregas"},
	"/posventa":                 {title: "Atención posventa"},
	"/nosotros":                 {title: "Nosotros", description: "Conocé la historia de Selecto: una aventura que empezó en 2026 entre amigos, familia y ganas de entrenar."},
	"/terminos-y-condiciones":   {title: "Términos y condiciones", description: "Términos y políticas comerciales de Selecto E-commerce."},
	"/boton-de-arrepentimiento": {title: "Botón de arrepentimiento", description: "Registrá tu solicitud de arrepentimiento ante Selecto sin crear una cuenta."},
}

// seoInfoPagePaths lists seoInfoPages in a stable order for the sitemap.
var seoInfoPagePaths = []string{"/contacto", "/ayuda", "/entregas", "/posventa", "/nosotros", "/terminos-y-condiciones", "/boton-de-arrepentimiento"}
