package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
)

func getIcon(s *Server, kind, id, tag string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("kind", kind)
	r.SetPathValue("id", id)
	r.Header.Set("If-None-Match", tag)
	w := httptest.NewRecorder()
	s.handleIcon(w, r)
	return w
}

func TestIconResources(t *testing.T) {
	base := t.TempDir()
	s := &Server{cfg: ServerConfig{Executor: maa.NewCLIExecutor(maa.CLIConfig{BundleRoot: base})}}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pic := image.NewRGBA(image.Rect(0, 0, 5, 5))
	for y := range 5 {
		for x := range 5 {
			pic.Set(x, y, color.Black)
			if x > 0 && x < 4 && y > 0 && y < 4 && (x != 2 || y != 2) {
				pic.Set(x, y, color.White)
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, pic); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "releases/a/data/resource")
	write(dir+"/item_index.json", []byte(`{"rock":{},"broken":{},"link":{},"huge":{}}`))
	write(dir+"/battle_data.json", []byte(`{"chars":{"char_1037_amiya3":{},"char_002_amiya":{}}}`))
	write(dir+"/template/items/rock.png", b.Bytes())
	write(dir+"/template/items/unknown.png", b.Bytes())
	write(dir+"/template/items/broken.png", []byte("invalid"))
	write(dir+"/template/items/huge.png", make([]byte, 1<<20+1))
	if err := os.Symlink("rock.png", dir+"/template/items/link.png"); err != nil {
		t.Fatal(err)
	}
	write(dir+"/template/avatar/char_002_amiya.png", b.Bytes())
	write(filepath.Join(base, "releases/b/data/resource/item_index.json"), []byte(`{"new":{}}`))
	write(filepath.Join(base, "releases/b/data/resource/template/items/new.png"), b.Bytes())
	activate := func(id string) {
		tmp := filepath.Join(base, "next")
		if err := os.Symlink("releases/"+id, tmp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(base, "current")); err != nil {
			t.Fatal(err)
		}
	}
	activate("a")
	for _, id := range []string{"broken", "link", "huge", "unknown", "../rock", "rock.png", ""} {
		w := getIcon(s, "items", id, "")
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(id, w.Code)
		}
	}
	if getIcon(s, "arbitrary", "rock", "").Code != 404 {
		t.Fatal("unknown kind")
	}
	if w := getIcon(s, "avatar", "char_1037_amiya3", ""); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), b.Bytes()) {
		t.Fatal("missing avatar fallback")
	}
	w := getIcon(s, "items", "rock", "")
	tag := w.Header().Get("ETag")
	if w.Code != 200 || tag == "" || getIcon(s, "items", "rock", tag).Code != 304 {
		t.Fatal("conditional request", w.Code)
	}
	got, err := png.Decode(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, edge := got.At(0, 0).RGBA()
	_, _, _, middle := got.At(2, 2).RGBA()
	if edge != 0 || middle != 65535 {
		t.Fatal(edge, middle)
	}
	if original, err := os.ReadFile(dir + "/template/items/rock.png"); err != nil || !bytes.Equal(original, b.Bytes()) {
		t.Fatal("changed template")
	}
	activate("b")
	if getIcon(s, "items", "rock", tag).Code != 404 || getIcon(s, "items", "new", "").Code != 200 {
		t.Fatal("bundle switch")
	}
	activate("a")
	if getIcon(s, "items", "rock", "").Code != 200 {
		t.Fatal("rollback")
	}
}

func TestInstalledIcons(t *testing.T) {
	if os.Getenv("CHECK_MAA_ICONS") != "1" {
		t.Skip("optional local MaaCore resources")
	}
	dir := filepath.Join(maa.DefaultDataDir(), "resource")
	s := &Server{}
	var battle struct{ Chars map[string]struct{} }
	b, err := os.ReadFile(filepath.Join(dir, "battle_data.json"))
	if err != nil || json.Unmarshal(b, &battle) != nil {
		t.Fatal("invalid battle data")
	}
	catalog := readCatalog(dir)
	check := func(kind, id string) {
		w := getIcon(s, kind, id, "")
		if _, err := png.Decode(w.Body); err != nil || w.Code != 200 {
			t.Errorf("%s %s: %d %v", kind, id, w.Code, err)
		}
	}
	count := 0
	for id := range battle.Chars {
		if strings.HasPrefix(id, "char_") {
			check("avatar", id)
			count++
		}
	}
	for id := range catalog.Items {
		check("items", id)
	}
	for _, op := range catalog.Operators {
		check("avatar", op.ID)
	}
	t.Logf("%d characters, %d items, %d recruit candidates", count, len(catalog.Items), len(catalog.Operators))
}
