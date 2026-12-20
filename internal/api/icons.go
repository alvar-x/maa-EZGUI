package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
)

var iconID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

type iconIndexCache struct {
	mu      sync.Mutex
	entries map[string]iconIndex
}
type iconIndex struct {
	info os.FileInfo
	ids  map[string]struct{}
}

// Reuse the two index key sets across rows. Recheck the active file on
// every request so a bundle switch or rollback never pins a previous index.
func (c *iconIndexCache) contains(root *os.Root, kind, id string) bool {
	name := "item_index.json"
	if kind == "avatar" {
		name = "battle_data.json"
	}
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]iconIndex)
	}
	idx := c.entries[kind]
	if idx.info == nil || !os.SameFile(idx.info, info) || idx.info.Size() != info.Size() || !idx.info.ModTime().Equal(info.ModTime()) {
		idx = iconIndex{info: info}
		decoder := json.NewDecoder(io.LimitReader(f, 16<<20))
		if kind == "avatar" {
			var battle struct{ Chars map[string]struct{} }
			if decoder.Decode(&battle) != nil {
				return false
			}
			idx.ids = battle.Chars
		} else if decoder.Decode(&idx.ids) != nil {
			return false
		}
		c.entries[kind] = idx
	}
	_, ok := idx.ids[id]
	return ok
}

func (s *Server) handleIcon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	kind, id := r.PathValue("kind"), r.PathValue("id")
	if !iconID.MatchString(id) || (kind != "items" && kind != "avatar") || (kind == "avatar" && !strings.HasPrefix(id, "char_")) {
		http.NotFound(w, r)
		return
	}
	dir, err := s.resourceDir(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	if !s.iconIndex.contains(root, kind, id) {
		http.NotFound(w, r)
		return
	}
	folder, err := root.OpenRoot("template/" + kind)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer folder.Close()
	raw := readIcon(folder, id)
	if raw == nil && kind == "avatar" && id == "char_1037_amiya3" {
		raw = readIcon(folder, "char_002_amiya")
	}
	if raw == nil {
		http.NotFound(w, r)
		return
	}
	tag := fmt.Sprintf(`"v1-%x-%x"`, sha256.Sum256([]byte(dir)), sha256.Sum256(raw))
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "image/png")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if kind == "items" {
		src, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		_ = png.Encode(w, maa.ClearBlackBorder(src))
		return
	}
	_, _ = w.Write(raw)
}

func readIcon(folder *os.Root, id string) []byte {
	const maxSize = 1 << 20
	name := id + ".png"
	info, err := folder.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil
	}
	f, err := folder.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(b) > maxSize {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width > 512 || cfg.Height > 512 {
		return nil
	}
	return b
}
