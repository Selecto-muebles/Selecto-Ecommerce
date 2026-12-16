package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/infrastructure/objectstore"
	"Selecto-Ecommerce/internal/jobs"
	"Selecto-Ecommerce/internal/repository/postgres"
	"Selecto-Ecommerce/internal/shared/utils"
	"Selecto-Ecommerce/internal/testsupport"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

type mediaLab struct {
	t      *testing.T
	pool   *pgxpool.Pool
	bucket *testsupport.Bucket
	router *gin.Engine
	cfg    *config.Config
}

func newMediaLab(t *testing.T) *mediaLab {
	pool := integrationPool(t)
	bucket := testsupport.NewBucket()
	t.Cleanup(bucket.Close)
	objects, err := objectstore.New(context.Background(), "test", bucket.URL)
	if err != nil {
		t.Fatal(err)
	}
	library := postgres.MediaRepository{Pool: pool, Objects: objects}
	db := &database.DB{Pool: pool}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	carousel := postgres.CarouselStore{Pool: pool, Media: library}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("email", "media@selecto.test") })
	r.GET("/admin/media", AdminListMediaHandler(library))
	r.POST("/admin/media", AdminStartMediaUploadHandler(library, "https://admin.test"))
	r.GET("/admin/media/:id", AdminGetMediaHandler(library))
	r.PATCH("/admin/media/:id", AdminUpdateMediaHandler(db, library))
	r.DELETE("/admin/media/:id", AdminDeleteMediaHandler(db, library))
	r.POST("/admin/media/:id/complete", AdminCompleteMediaUploadHandler(db, library, logger))
	r.POST("/admin/media/:id/replace", AdminReplaceMediaHandler(library))
	r.POST("/admin/products/:id/images", AdminUploadProductImageHandler(db, library))
	r.GET("/product-images/:id", ProductImageHandler(db, library))
	r.GET("/media/:key", PublicMediaHandler(library))
	r.GET("/carousel-images/:id", CarouselImageHandler(carousel, false))
	return &mediaLab{t, pool, bucket, r, &config.Config{MediaBucket: "test", MediaStorageEndpoint: bucket.URL}}
}

func (l *mediaLab) call(method, path, body string, headers ...string) (*httptest.ResponseRecorder, map[string]any) {
	l.t.Helper()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	request.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	l.router.ServeHTTP(w, request)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// upload follows the browser flow: declare, PUT to the bucket, confirm.
func (l *mediaLab) upload(name, mime string, content []byte) (string, *httptest.ResponseRecorder, map[string]any) {
	l.t.Helper()
	w, out := l.call("POST", "/admin/media", fmt.Sprintf(`{"filename":%q,"mime_type":%q,"size_bytes":%d,"folder":"Verano","tags":["Promo"," promo ","video"]}`, name, mime, len(content)))
	if w.Code != 201 {
		l.t.Fatalf("start upload: %d %s", w.Code, w.Body.String())
	}
	request, _ := http.NewRequest(http.MethodPut, out["upload_url"].(string), bytes.NewReader(content))
	response, err := http.DefaultClient.Do(request)
	if err != nil || response.StatusCode != 200 {
		l.t.Fatalf("bucket upload: %v", err)
	}
	_ = response.Body.Close()
	id := out["id"].(string)
	w, out = l.call("POST", "/admin/media/"+id+"/complete", "")
	return id, w, out
}

func uniquePNG(width, height int) []byte {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	seed := time.Now().UnixNano()
	for x := range width {
		for y := range height {
			picture.Set(x, y, color.RGBA{uint8(seed >> 8), uint8(seed >> 16), uint8(x*y + int(seed>>24)), 255})
		}
	}
	var out bytes.Buffer
	_ = png.Encode(&out, picture)
	return out.Bytes()
}

func (l *mediaLab) product(name string) int {
	var id int
	if err := l.pool.QueryRow(context.Background(), "INSERT INTO products(name,price,stock,active) VALUES($1,100,5,TRUE) RETURNING id", name).Scan(&id); err != nil {
		l.t.Fatal(err)
	}
	l.t.Cleanup(func() {
		ctx := context.Background()
		_, _ = l.pool.Exec(ctx, "DELETE FROM products WHERE id=$1", id)
		_, _ = l.pool.Exec(ctx, "DELETE FROM carousel_slides WHERE product_id=$1 OR title='Media lab'", id)
		_, _ = l.pool.Exec(ctx, "DELETE FROM media_assets WHERE created_by IN ('media@selecto.test','migracion-biblioteca')")
		_, _ = l.pool.Exec(ctx, "DELETE FROM audit_logs WHERE actor_email='media@selecto.test'")
	})
	return id
}

func TestMediaLibraryUploadUseReplaceAndDelete(t *testing.T) {
	lab := newMediaLab(t)
	product := utils.EncodeID(lab.product("Media lab"))

	first, w, out := lab.upload(`C:\fotos\tapa.png`, "image/png", uniquePNG(400, 300))
	if w.Code != 200 || out["width"] != 400.0 || out["filename"] != "tapa.png" || len(out["tags"].([]any)) != 2 {
		t.Fatalf("complete: %d %v", w.Code, out)
	}
	key := out["url"].(string)
	if w, _ := lab.call("GET", key+"?w=240&f=webp", ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" || w.Header().Get("Cache-Control") != immutableMediaCache {
		t.Fatalf("public rendition: %d %v", w.Code, w.Header())
	}
	if w, _ := lab.call("GET", "/media/AAAAAAAAAAAAAAAAAAAAAA", ""); w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unknown key: %d", w.Code)
	}

	// A file that is not what it claims is rejected and leaves nothing behind.
	before := len(lab.bucket.Objects)
	if _, w, _ := lab.upload("falso.png", "image/png", []byte("<script>alert(1)</script>")); w.Code != 400 || len(lab.bucket.Objects) != before {
		t.Fatalf("fake image: %d, objects %d -> %d", w.Code, before, len(lab.bucket.Objects))
	}
	for _, body := range []string{
		`{"filename":"a.svg","mime_type":"image/svg+xml","size_bytes":10}`,
		`{"filename":"a.mp4","mime_type":"video/mp4","size_bytes":104857601}`,
		`{"filename":"","mime_type":"image/png","size_bytes":10}`,
	} {
		if w, _ := lab.call("POST", "/admin/media", body); w.Code != 400 {
			t.Fatalf("%s accepted: %d", body, w.Code)
		}
	}

	if w, _ := lab.call("POST", "/admin/products/"+product+"/images", `{"asset_id":"`+first+`"}`); w.Code != 201 {
		t.Fatalf("attach: %d %s", w.Code, w.Body.String())
	}
	productID, _ := utils.DecodeID(product)
	photos, _ := productImages(context.Background(), &database.DB{Pool: lab.pool}, productID)
	if len(photos) != 1 {
		t.Fatalf("photos: %v", photos)
	}
	if w, _ := lab.call("GET", photos[0].URL+"?w=240", ""); w.Code != 200 {
		t.Fatalf("product photo from the bucket: %d %s", w.Code, w.Body.String())
	}
	if w, _ := lab.call("DELETE", "/admin/media/"+first, ""); w.Code != 409 {
		t.Fatalf("a published file was deleted: %d", w.Code)
	}

	second, _, _ := lab.upload("nueva.png", "image/png", uniquePNG(500, 500))
	_, detail := lab.call("GET", "/admin/media/"+first, "")
	usage, _ := json.Marshal(detail["usages"].([]any)[0])
	if w, out := lab.call("POST", "/admin/media/"+first+"/replace", `{"with":"`+second+`","usage":`+string(usage)+`}`); w.Code != 200 || out["changed"] != 1.0 {
		t.Fatalf("replace: %d %v", w.Code, out)
	}
	replaced, _ := productImages(context.Background(), &database.DB{Pool: lab.pool}, productID)
	if len(replaced) != 1 || replaced[0].ID == photos[0].ID {
		t.Fatalf("a cached address was reused: %v -> %v", photos, replaced)
	}
	if w, _ := lab.call("DELETE", "/admin/media/"+first, ""); w.Code != 204 {
		t.Fatalf("delete free file: %d", w.Code)
	}
	if w, _ := lab.call("GET", key, ""); w.Code != 404 {
		t.Fatalf("deleted file still public: %d", w.Code)
	}
	if _, out := lab.call("GET", "/admin/media?folder=Verano&tag=promo&q=nueva", ""); out["total"] != 1.0 {
		t.Fatalf("search: %v", out)
	}
}

func TestMediaLibraryVideoIsServedInBoundedRanges(t *testing.T) {
	lab := newMediaLab(t)
	lab.product("Media lab video")
	clip, err := os.ReadFile("../../../service/catalog/testdata/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	// Trailing free space makes the clip larger than one answer without changing it.
	padding := make([]byte, 9<<20)
	copy(padding[:8], []byte{0x00, 0x90, 0x00, 0x00, 'f', 'r', 'e', 'e'})
	_, w, out := lab.upload("clip.mp4", "video/mp4", append(clip, padding...))
	if w.Code != 200 || out["kind"] != "video" || out["duration_ms"].(float64) <= 0 {
		t.Fatalf("video: %d %v", w.Code, out)
	}
	w, _ = lab.call("GET", out["url"].(string), "", "Range", "bytes=0-")
	if w.Code != http.StatusPartialContent || w.Body.Len() != maxVideoRange {
		t.Fatalf("open range: %d with %d bytes", w.Code, w.Body.Len())
	}
	w, _ = lab.call("GET", out["url"].(string), "", "Range", "bytes=4-7")
	if w.Body.String() != "ftyp" {
		t.Fatalf("short range: %q", w.Body.String())
	}
}

func TestMediaJobsMoveBytesOutOfPostgresWithoutChangingThem(t *testing.T) {
	lab := newMediaLab(t)
	ctx := context.Background()
	product := lab.product("Media lab job")
	photo, cover := uniquePNG(320, 200), uniquePNG(1000, 400)
	var imageID, slideID int
	if err := lab.pool.QueryRow(ctx, `INSERT INTO product_images(product_id,mime_type,alt_text,content,size_bytes) VALUES($1,'image/png','Foto',$2,$3) RETURNING id`, product, photo, len(photo)).Scan(&imageID); err != nil {
		t.Fatal(err)
	}
	if err := lab.pool.QueryRow(ctx, `INSERT INTO carousel_slides(title,alt_text,cta_label,target_kind,product_id,active,content,mime_type) VALUES('Media lab','x','x','product',$1,TRUE,$2,'image/png') RETURNING id`, product, cover).Scan(&slideID); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db := &database.DB{Pool: lab.pool}
	stored := func() (n int) {
		_ = lab.pool.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM product_images WHERE id=$1 AND content IS NOT NULL)+(SELECT COUNT(*) FROM carousel_slides WHERE id=$2 AND content IS NOT NULL)`, imageID, slideID).Scan(&n)
		return n
	}
	// Purging before copying must not touch anything.
	if err := jobs.Run(ctx, jobs.MediaPurge, db, lab.cfg, logger); err != nil || stored() != 2 {
		t.Fatalf("early purge: %v, stored %d", err, stored())
	}
	for range 2 {
		if err := jobs.Run(ctx, jobs.MediaMigrate, db, lab.cfg, logger); err != nil || stored() != 2 {
			t.Fatalf("migrate: %v, stored %d", err, stored())
		}
	}
	// While the database keeps its copy, a storage outage does not hide photos.
	saved := lab.bucket.Objects
	lab.bucket.Objects = map[string][]byte{}
	for _, path := range []string{"/product-images/" + utils.EncodeID(imageID), fmt.Sprintf("/carousel-images/%d", slideID)} {
		if w, _ := lab.call("GET", path, ""); w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("%s without storage: %d", path, w.Code)
		}
	}
	lab.bucket.Objects = saved
	// A damaged copy blocks the purge of that row.
	var object string
	if err := lab.pool.QueryRow(ctx, `SELECT a.object_name FROM product_images i JOIN media_assets a ON a.id=i.asset_id WHERE i.id=$1`, imageID).Scan(&object); err != nil {
		t.Fatal(err)
	}
	good := lab.bucket.Objects[object]
	lab.bucket.Objects[object] = append([]byte("x"), good[1:]...)
	if err := jobs.Run(ctx, jobs.MediaPurge, db, lab.cfg, logger); err == nil || stored() != 1 {
		t.Fatalf("purge with a damaged copy: %v, stored %d", err, stored())
	}
	lab.bucket.Objects[object] = good
	if err := jobs.Run(ctx, jobs.MediaPurge, db, lab.cfg, logger); err != nil || stored() != 0 {
		t.Fatalf("purge: %v, stored %d", err, stored())
	}
	if w, _ := lab.call("GET", "/product-images/"+utils.EncodeID(imageID), ""); !bytes.Equal(w.Body.Bytes(), photo) {
		t.Fatalf("the photo changed after the move: %d", w.Code)
	}
	if w, _ := lab.call("GET", fmt.Sprintf("/carousel-images/%d", slideID), ""); !bytes.Equal(w.Body.Bytes(), cover) {
		t.Fatalf("the cover changed after the move: %d", w.Code)
	}
	if w, _ := lab.call("GET", fmt.Sprintf("/carousel-images/%d?w=960", slideID), ""); w.Code != 200 || w.Body.Len() == 0 {
		t.Fatalf("cover rendition: %d", w.Code)
	}
}
