package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JeremiahM37/librarr/internal/download"
	"github.com/JeremiahM37/librarr/internal/scheduler"
)

// A work is what a person shelves: a series with its volumes, or a single
// book. The library stores files; these endpoints group them so the UI can
// show one cover per work and a page per series.

var (
	workExt     = regexp.MustCompile(`(?i)\.(cbz|cbr|cb7|epub|pdf|mobi|azw3|m4b|mp3|zip)$`)
	workTail    = regexp.MustCompile(`(?i)\s*[:(\[].*$`)
	workVolTail = regexp.MustCompile(`(?i)\s+(?:-\s*)?(?:tome|vol(?:ume)?|t|book|livre)\s*\.?\s*\d+.*$`)
	workNumTail = regexp.MustCompile(`\s+(?:v\d+|\d+)\s*$`)
	workSeps    = regexp.MustCompile(`[._]+`)
)

// workTitle strips a file or release title down to the work's name.
func workTitle(title string) string {
	t := workExt.ReplaceAllString(strings.TrimSpace(title), "")
	t = workSeps.ReplaceAllString(t, " ")
	t = workTail.ReplaceAllString(t, "")
	t = workVolTail.ReplaceAllString(t, "")
	for i := 0; i < 2; i++ {
		t = workNumTail.ReplaceAllString(t, "")
	}
	return strings.TrimSpace(t)
}

// workOf returns the key and display title of the work a library item
// belongs to. Mangas are filed one folder per series, which names the work
// better than the file; everything else goes by its cleaned title.
func workOf(mediaType, title, filePath string) (key, name string) {
	dir := path.Base(path.Dir(strings.ReplaceAll(filePath, "\\", "/")))
	if mediaType == "manga" && dir != "" && dir != "." && dir != "/" && !strings.HasPrefix(dir, "_") {
		name = dir
	} else {
		name = workTitle(title)
		if name == "" {
			name = strings.TrimSpace(title)
		}
	}
	return mediaType + ":" + scheduler.SeriesKey(name), name
}

type workJSON struct {
	Key       string                   `json:"key"`
	Title     string                   `json:"title"`
	Author    string                   `json:"author,omitempty"`
	MediaType string                   `json:"media_type"`
	CoverURL  string                   `json:"cover_url,omitempty"`
	Volumes   []int                    `json:"volumes"`
	Count     int                      `json:"count"`
	LastAdded string                   `json:"last_added"`
	Items     []map[string]interface{} `json:"items,omitempty"`
}

// loadWorks groups every library item of mediaType ("" = all) into works,
// most recently added first.
func (s *Server) loadWorks(mediaType string) ([]*workJSON, error) {
	items, _, err := s.db.FindItems(mediaType, "", 20000, 0)
	if err != nil {
		return nil, err
	}
	rows := s.libraryItemsJSON(items)
	byKey := map[string]*workJSON{}
	var order []*workJSON
	for i, it := range items {
		key, name := workOf(it.MediaType, it.Title, it.FilePath)
		w := byKey[key]
		if w == nil {
			w = &workJSON{Key: key, Title: name, MediaType: it.MediaType}
			byKey[key] = w
			order = append(order, w)
		}
		w.Items = append(w.Items, rows[i])
		w.Count++
		if w.Author == "" {
			w.Author = it.Author
		}
		if c, _ := rows[i]["cover_url"].(string); w.CoverURL == "" && strings.HasPrefix(c, "/") {
			w.CoverURL = c
		}
		added := it.AddedAt.Format(time.RFC3339)
		if added > w.LastAdded {
			w.LastAdded = added
		}
		if v, ok := download.FileVolume(it.FilePath); ok {
			w.Volumes = append(w.Volumes, v)
		}
	}
	for _, w := range order {
		w.Volumes = uniqueSorted(w.Volumes)
	}
	sort.SliceStable(order, func(a, b int) bool { return order[a].LastAdded > order[b].LastAdded })
	return order, nil
}

func uniqueSorted(v []int) []int {
	sort.Ints(v)
	out := v[:0]
	for i, n := range v {
		if i == 0 || n != v[i-1] {
			out = append(out, n)
		}
	}
	if out == nil {
		return []int{}
	}
	return out
}

// handleWorks lists the library as works (one entry per series or book).
func (s *Server) handleWorks(w http.ResponseWriter, r *http.Request) {
	mediaType := r.URL.Query().Get("type")
	if mediaType == "all" {
		mediaType = ""
	}
	works, err := s.loadWorks(mediaType)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to load library", err)
		return
	}
	for _, wk := range works {
		wk.Items = nil
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"works": works, "total": len(works)})
}

// handleWork returns one work: its files, the volumes Kavita holds (also
// those imported outside Librarr) and the wanted row following it, if any.
func (s *Server) handleWork(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	mediaType, _, _ := strings.Cut(key, ":")
	works, err := s.loadWorks(mediaType)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to load library", err)
		return
	}
	var work *workJSON
	for _, wk := range works {
		if wk.Key == key {
			work = wk
			break
		}
	}
	if work == nil {
		writeError(w, http.StatusNotFound, "Work not found", nil)
		return
	}
	owned := map[int]bool{}
	for _, v := range work.Volumes {
		owned[v] = true
	}
	resp := map[string]interface{}{"work": work}
	if s.kavita != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		ks, ok := s.kavita.Series(ctx, work.Title, work.MediaType)
		cancel()
		if ok {
			for v := range ks.Owned {
				owned[v] = true
			}
			kv := map[string]interface{}{"series_id": ks.SeriesID}
			if base := s.kavitaPublicURL(); base != "" {
				kv["url"] = base + "/library/" + strconv.Itoa(ks.LibraryID) + "/series/" + strconv.Itoa(ks.SeriesID)
			}
			if work.CoverURL == "" {
				work.CoverURL = "/api/kavita/cover?seriesId=" + strconv.Itoa(ks.SeriesID)
			}
			resp["kavita"] = kv
		} else {
			resp["kavita_unavailable"] = true
		}
	}
	vols := make([]int, 0, len(owned))
	for v := range owned {
		vols = append(vols, v)
	}
	sort.Ints(vols)
	resp["owned_volumes"] = vols
	if wl, err := s.db.GetWishlist(); err == nil {
		want := scheduler.SeriesKey(work.Title)
		for _, it := range wl {
			if it.MediaType == work.MediaType && scheduler.SeriesKey(it.Title) == want {
				resp["wanted"] = map[string]interface{}{"id": it.ID, "monitored": it.Monitored, "last_result": it.LastResult}
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// kavitaCoverRelay turns a Kavita cover path ("/api/image/series-cover?seriesId=651")
// into the relay URL browsers can load, or "" for anything else.
func kavitaCoverRelay(coverPath string) string {
	u, err := url.Parse(coverPath)
	if err != nil {
		return ""
	}
	switch path.Base(u.Path) {
	case "series-cover":
		if id, err := strconv.Atoi(u.Query().Get("seriesId")); err == nil && id > 0 {
			return "/api/kavita/cover?seriesId=" + strconv.Itoa(id)
		}
	case "volume-cover":
		if id, err := strconv.Atoi(u.Query().Get("volumeId")); err == nil && id > 0 {
			return "/api/kavita/cover?volumeId=" + strconv.Itoa(id)
		}
	}
	return ""
}

// handleKavitaCover relays a Kavita cover. Only numeric series or volume ids
// are accepted: the relay cannot be steered to any other Kavita endpoint.
func (s *Server) handleKavitaCover(w http.ResponseWriter, r *http.Request) {
	if s.kavita == nil {
		http.NotFound(w, r)
		return
	}
	kind, raw := "series-cover", r.URL.Query().Get("seriesId")
	if raw == "" {
		kind, raw = "volume-cover", r.URL.Query().Get("volumeId")
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "Invalid cover id", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	resp, err := s.kavita.Image(ctx, kind, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "image/") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 20<<20))
}
