package uikit

import (
	"os"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

const defaultMaxCachedImages = 32

type cachedImageEntry struct {
	size  int64
	mtime int64
	src   ui.ImageSource
}

// ImageCache is a bounded in-memory LRU cache of decoded MyGo ImageSources
// for OCR extracted figures/tables. Bounding prevents RAM bloat and allows
// instant reclamation via Clear() when the Floating Notebook hides to tray.
type ImageCache struct {
	mu      sync.Mutex
	max     int
	entries map[string]cachedImageEntry
	order   []string
}

// NewImageCache creates an ImageCache bounded to maxEntries decoded images.
func NewImageCache(maxEntries int) *ImageCache {
	if maxEntries <= 0 {
		maxEntries = defaultMaxCachedImages
	}
	return &ImageCache{
		max:     maxEntries,
		entries: make(map[string]cachedImageEntry, maxEntries),
	}
}

// Load decodes path on demand and caches the resulting ui.ImageSource.
// Returns nil cleanly when path does not exist or cannot be decoded.
func (c *ImageCache) Load(path string) ui.ImageSource {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > 24<<20 {
		return nil
	}
	sz := info.Size()
	mt := info.ModTime().UnixNano()

	c.mu.Lock()
	if cur, ok := c.entries[p]; ok && cur.size == sz && cur.mtime == mt {
		c.mu.Unlock()
		return cur.src
	}
	c.mu.Unlock()

	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[p]; !exists {
		c.order = append(c.order, p)
		if len(c.order) > c.max {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, evict)
		}
	}
	c.entries[p] = cachedImageEntry{size: sz, mtime: mt, src: src}
	return src
}

// Len returns the number of currently cached decoded images.
func (c *ImageCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Clear releases all decoded image references immediately to keep tray RSS low.
func (c *ImageCache) Clear() {
	c.mu.Lock()
	c.entries = make(map[string]cachedImageEntry, c.max)
	c.order = c.order[:0]
	c.mu.Unlock()
}
