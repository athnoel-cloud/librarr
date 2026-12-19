package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/models"
)

func TestWorkOf(t *testing.T) {
	cases := []struct{ media, title, path, want string }{
		{"manga", "Dreamland.T20.v2.cbz", "/lib/_cibles/Dreamland/Dreamland - Vol. 20.cbz", "Dreamland"},
		{"manga", "Dandadan T16", "/lib/_cibles/Dandadan/Dandadan - Vol. 16.cbz", "Dandadan"},
		{"ebook", "Primal Hunter 5: A LitRPG Adventure (The Primal Hunter)", "/lib/Zogarth/x.epub", "Primal Hunter"},
		{"ebook", "Zogarth - Primal Hunter - Tome 6 (2026)", "/lib/a/b.epub", "Zogarth - Primal Hunter"},
		{"ebook", "La soumission librement consentie", "/lib/a/b.epub", "La soumission librement consentie"},
		{"manga", "Loose.T01.cbz", "/lib/_manga-incoming/Loose.T01.cbz", "Loose"},
	}
	for _, c := range cases {
		if _, got := workOf(c.media, c.title, c.path); got != c.want {
			t.Errorf("workOf(%q) = %q, want %q", c.title, got, c.want)
		}
	}
	k1, _ := workOf("manga", "a", "/x/Dandadan/a.cbz")
	k2, _ := workOf("manga", "b", "/y/dandadan/b.cbz")
	if k1 != k2 {
		t.Errorf("same series in two folders should share a key: %q vs %q", k1, k2)
	}
}

func TestKavitaCoverRelay(t *testing.T) {
	cases := map[string]string{
		"/api/image/series-cover?seriesId=651": "/api/kavita/cover?seriesId=651",
		"/api/image/volume-cover?volumeId=12":  "/api/kavita/cover?volumeId=12",
		"/api/image/series-cover?seriesId=abc": "",
		"/api/Account/login":                   "",
	}
	for in, want := range cases {
		if got := kavitaCoverRelay(in); got != want {
			t.Errorf("kavitaCoverRelay(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHandleWorksGroupsVolumes(t *testing.T) {
	database := newTestDB(t)
	s := &Server{cfg: &config.Config{}, db: database}
	now := time.Now()
	for i, it := range []models.LibraryItem{
		{Title: "Dreamland.T19.cbz", FilePath: "/lib/_cibles/Dreamland/Dreamland - Vol. 19.cbz", MediaType: "manga", FileFormat: "cbz", AddedAt: now.Add(-2 * time.Hour)},
		{Title: "Dreamland.T20.cbz", FilePath: "/lib/_cibles/Dreamland/Dreamland - Vol. 20.cbz", MediaType: "manga", FileFormat: "cbz", AddedAt: now.Add(-time.Hour)},
		{Title: "Dune", FilePath: "/lib/Herbert/Dune.epub", MediaType: "ebook", FileFormat: "epub", AddedAt: now},
	} {
		it := it
		it.ContentHash = string(rune('a' + i))
		if _, err := database.AddItem(&it); err != nil {
			t.Fatal(err)
		}
	}
	rr := httptest.NewRecorder()
	s.handleWorks(rr, httptest.NewRequest("GET", "/api/works?type=all", nil))
	var out struct {
		Works []workJSON `json:"works"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != 200 {
		t.Fatalf("HTTP %d %v %s", rr.Code, err, rr.Body.String())
	}
	if len(out.Works) != 2 {
		t.Fatalf("want 2 works, got %+v", out.Works)
	}
	var dl *workJSON
	for i := range out.Works {
		if out.Works[i].Title == "Dreamland" {
			dl = &out.Works[i]
		}
	}
	if dl == nil || dl.Count != 2 || len(dl.Volumes) != 2 || dl.Volumes[0] != 19 || dl.Volumes[1] != 20 {
		t.Fatalf("Dreamland should hold volumes 19 and 20: %+v", dl)
	}

	rr = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/works/"+dl.Key, nil)
	req.SetPathValue("key", dl.Key)
	s.handleWork(rr, req)
	if rr.Code != 200 {
		t.Fatalf("work page HTTP %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/works/manga:nope", nil)
	req.SetPathValue("key", "manga:nope")
	s.handleWork(rr, req)
	if rr.Code != 404 {
		t.Fatalf("unknown work: HTTP %d", rr.Code)
	}
}

func TestSearchContextOwnedVolumes(t *testing.T) {
	database := newTestDB(t)
	s := &Server{cfg: &config.Config{}, db: database}
	for i, it := range []models.LibraryItem{
		{Title: "Dreamland.T19.cbz", FilePath: "/lib/_cibles/Dreamland/Dreamland - Vol. 19.cbz", MediaType: "manga", FileFormat: "cbz", AddedAt: time.Now()},
		{Title: "Dreamland.T20.cbz", FilePath: "/lib/_cibles/Dreamland/Dreamland - Vol. 20.cbz", MediaType: "manga", FileFormat: "cbz", AddedAt: time.Now()},
	} {
		it := it
		it.ContentHash = string(rune('a' + i))
		if _, err := database.AddItem(&it); err != nil {
			t.Fatal(err)
		}
	}
	rr := httptest.NewRecorder()
	s.handleSearchContext(rr, httptest.NewRequest("GET", "/api/search/context?q=Dreamland+T21&type=manga", nil))
	var out struct {
		Title   string `json:"title"`
		WorkKey string `json:"work_key"`
		Owned   []int  `json:"owned_volumes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || rr.Code != 200 {
		t.Fatalf("HTTP %d %v %s", rr.Code, err, rr.Body.String())
	}
	if out.Title != "Dreamland" || out.WorkKey == "" || len(out.Owned) != 2 || out.Owned[0] != 19 {
		t.Fatalf("unexpected context: %+v", out)
	}
	rr = httptest.NewRecorder()
	s.handleSearchContext(rr, httptest.NewRequest("GET", "/api/search/context?q=", nil))
	if rr.Code != 400 {
		t.Fatalf("empty query: HTTP %d", rr.Code)
	}
}
