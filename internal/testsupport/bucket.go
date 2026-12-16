// Package testsupport holds fakes shared by integration tests.
package testsupport

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Bucket is an in-memory stand-in for the Cloud Storage JSON API.
type Bucket struct {
	*httptest.Server
	mu      sync.Mutex
	Objects map[string][]byte
}

func NewBucket() *Bucket {
	bucket := &Bucket{Objects: map[string][]byte{}}
	bucket.Server = httptest.NewServer(http.HandlerFunc(bucket.serve))
	return bucket
}

func (b *Bucket) serve(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/upload/") {
		name := r.URL.Query().Get("name")
		if _, exists := b.Objects[name]; exists {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		if r.Method == http.MethodPost && r.URL.Query().Get("uploadType") == "resumable" {
			w.Header().Set("Location", b.URL+"/upload/session?name="+url.QueryEscape(name))
			return
		}
		b.Objects[name], _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte("{}"))
		return
	}
	_, escaped, _ := strings.Cut(r.URL.EscapedPath(), "/o/")
	name, _ := url.PathUnescape(escaped)
	content, exists := b.Objects[name]
	if !exists {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch {
	case r.Method == http.MethodDelete:
		delete(b.Objects, name)
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Query().Get("alt") == "media":
		var from, to int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to); err != nil || from >= len(content) {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(content[from:min(to+1, len(content))])
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"size": strconv.Itoa(len(content))})
	}
}
