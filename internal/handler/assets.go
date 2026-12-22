package handler

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	cacheForever    = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
)

type asset struct {
	contentType string
	version     string // hash of the content
	raw         []byte
	gzipped     []byte // nil if compressing does not pay off
}

// Assets serves the static files from memory. URL adds a content hash to each
// address, so browsers can keep a file until its content changes.
type Assets struct {
	files map[string]*asset
}

// NewAssets loads and compresses all files below dir.
func NewAssets(files fs.FS, dir string) (*Assets, error) {
	root, err := fs.Sub(files, dir)
	if err != nil {
		return nil, err
	}
	a := &Assets{files: map[string]*asset{}}
	err = fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		a.files[name] = &asset{
			contentType: contentType(name),
			version:     hex.EncodeToString(sum[:6]),
			raw:         raw,
			gzipped:     compress(raw),
		}
		return nil
	})
	return a, err
}

// contentType does not rely on the MIME database of the host for the types in use.
func contentType(name string) string {
	switch ext := path.Ext(name); ext {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	default:
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
		return "application/octet-stream"
	}
}

// compress returns nil if gzip saves less than a tenth (e.g. for woff2 fonts).
func compress(raw []byte) []byte {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	if _, err := w.Write(raw); err != nil {
		return nil
	}
	if err := w.Close(); err != nil || buf.Len() > len(raw)*9/10 {
		return nil
	}
	return buf.Bytes()
}

// URL returns the versioned address of a static file, e.g. "css/app.css".
func (a *Assets) URL(name string) (string, error) {
	f, ok := a.files[name]
	if !ok {
		return "", fmt.Errorf("unknown static file %q", name)
	}
	return "/static/" + name + "?v=" + f.version, nil
}

// Serve handles GET and HEAD requests for /static/*filepath.
func (a *Assets) Serve(c *gin.Context) {
	f, ok := a.files[strings.TrimPrefix(c.Param("filepath"), "/")]
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}

	h := c.Writer.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Cache-Control", cacheRevalidate)
	if c.Query("v") == f.version {
		h.Set("Cache-Control", cacheForever)
	}

	body, etag := f.raw, f.version
	if f.gzipped != nil {
		h.Add("Vary", "Accept-Encoding")
		if acceptsGzip(c.Request) {
			body, etag = f.gzipped, f.version+"-gz"
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(body)))
			c.Request.Header.Del("Range")
		}
	}
	h.Set("ETag", `"`+etag+`"`)
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(body))
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		q, found := strings.CutPrefix(strings.ReplaceAll(params, " ", ""), "q=")
		if !found {
			return true
		}
		weight, err := strconv.ParseFloat(q, 64)
		return err == nil && weight > 0
	}
	return false
}
