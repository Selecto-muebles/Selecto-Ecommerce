// Package objectstore talks to one private Cloud Storage bucket over its JSON
// API, with the identity of the Cloud Run service.
package objectstore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"Selecto-Ecommerce/internal/service/media"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const defaultEndpoint = "https://storage.googleapis.com"

type Bucket struct {
	name     string
	endpoint string
	client   *http.Client
}

// New connects to the bucket. A custom endpoint (local development and tests)
// is called without credentials.
func New(ctx context.Context, name, endpoint string) (*Bucket, error) {
	bucket := &Bucket{name: name, endpoint: strings.TrimRight(endpoint, "/"), client: &http.Client{Timeout: 90 * time.Second}}
	if bucket.endpoint != "" {
		return bucket, nil
	}
	bucket.endpoint = defaultEndpoint
	source, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/devstorage.read_write")
	if err != nil {
		return nil, fmt.Errorf("media storage credentials: %w", err)
	}
	bucket.client.Transport = &oauth2.Transport{Source: source, Base: http.DefaultTransport}
	return bucket, nil
}

func (b *Bucket) objectURL(name string) string {
	return b.endpoint + "/storage/v1/b/" + url.PathEscape(b.name) + "/o/" + url.PathEscape(name)
}

func (b *Bucket) uploadURL(name, uploadType string) string {
	// ifGenerationMatch=0: an existing object is never overwritten.
	query := url.Values{"uploadType": {uploadType}, "name": {name}, "ifGenerationMatch": {"0"}}
	return b.endpoint + "/upload/storage/v1/b/" + url.PathEscape(b.name) + "/o?" + query.Encode()
}

func (b *Bucket) do(ctx context.Context, method, target string, body io.Reader, headers map[string]string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := b.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("media storage request failed: %w", err)
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	_ = response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, media.ErrNotFound
	}
	return nil, fmt.Errorf("media storage answered %d", response.StatusCode)
}

// StartUpload opens a resumable session. The returned address authorizes one
// object of exactly that size, from the admin origin, and expires by itself.
func (b *Bucket) StartUpload(ctx context.Context, name, mime string, size int64, origin string) (string, error) {
	metadata, _ := json.Marshal(map[string]string{"contentType": mime, "cacheControl": "private, max-age=0"})
	response, err := b.do(ctx, http.MethodPost, b.uploadURL(name, "resumable"), bytes.NewReader(metadata), map[string]string{
		"Content-Type": "application/json; charset=UTF-8", "X-Upload-Content-Type": mime,
		"X-Upload-Content-Length": strconv.FormatInt(size, 10), "Origin": origin,
	})
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	session := response.Header.Get("Location")
	if session == "" {
		return "", fmt.Errorf("media storage did not return an upload session")
	}
	return session, nil
}

func (b *Bucket) Size(ctx context.Context, name string) (int64, error) {
	response, err := b.do(ctx, http.MethodGet, b.objectURL(name)+"?fields=size", nil, nil)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	var object struct {
		Size string `json:"size"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&object); err != nil {
		return 0, err
	}
	return strconv.ParseInt(object.Size, 10, 64)
}

func (b *Bucket) Put(ctx context.Context, name, mime string, content []byte) error {
	response, err := b.do(ctx, http.MethodPost, b.uploadURL(name, "media"), bytes.NewReader(content), map[string]string{"Content-Type": mime})
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (b *Bucket) ReadRange(ctx context.Context, name string, offset, length int64) ([]byte, error) {
	response, err := b.do(ctx, http.MethodGet, b.objectURL(name)+"?alt=media", nil, map[string]string{
		"Range": fmt.Sprintf("bytes=%d-%d", offset, offset+length-1),
	})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusPartialContent && offset != 0 {
		return nil, fmt.Errorf("media storage ignored the requested range")
	}
	return io.ReadAll(io.LimitReader(response.Body, length))
}

func (b *Bucket) Delete(ctx context.Context, name string) error {
	response, err := b.do(ctx, http.MethodDelete, b.objectURL(name), nil, nil)
	if err != nil {
		return err
	}
	return response.Body.Close()
}
