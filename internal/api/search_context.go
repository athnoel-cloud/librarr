package api

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JeremiahM37/librarr/internal/scheduler"
)

var htmlTag = regexp.MustCompile(`<[^>]+>`)

// handleSearchContext tells the search screen what the query is about: the
// work as the library knows it (cover, author, volumes already owned, in
// Kavita too) and a summary (Kavita's first, else Open Library's). The
// releases themselves still come from the search stream; this only frames
// them, so every part is optional and a slow source is cut short.
func (s *Server) handleSearchContext(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	media := r.URL.Query().Get("type")
	if media != "manga" && media != "audiobook" {
		media = "ebook"
	}
	if q == "" || len(q) > 200 {
		writeError(w, http.StatusBadRequest, "Invalid query", nil)
		return
	}
	name := workTitle(q)
	if name == "" {
		name = q
	}
	out := map[string]interface{}{"title": name, "media_type": media}
	owned := map[int]bool{}
	want := scheduler.SeriesKey(name)
	if works, err := s.loadWorks(""); err == nil {
		for _, wk := range works {
			if scheduler.SeriesKey(wk.Title) != want {
				continue
			}
			if wk.MediaType == media || out["work_key"] == nil {
				out["work_key"], out["title"] = wk.Key, wk.Title
				if wk.CoverURL != "" {
					out["cover_url"] = wk.CoverURL
				}
				if wk.Author != "" {
					out["author"] = wk.Author
				}
			}
			for _, v := range wk.Volumes {
				owned[v] = true
			}
		}
	}
	if s.kavita != nil {
		// Audiobooks have no Kavita series; their books may.
		kmedia := media
		if kmedia == "audiobook" {
			kmedia = "ebook"
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		if ks, ok := s.kavita.Series(ctx, name, kmedia); ok {
			for v := range ks.Owned {
				owned[v] = true
			}
			if _, has := out["cover_url"]; !has {
				out["cover_url"] = "/api/kavita/cover?seriesId=" + strconv.Itoa(ks.SeriesID)
			}
			if sum := s.kavita.Summary(ctx, ks.SeriesID); sum != "" {
				out["summary"], out["summary_source"] = htmlTag.ReplaceAllString(sum, ""), "Kavita"
			}
		}
		cancel()
	}
	if _, has := out["summary"]; !has && s.metadataClient != nil && media != "manga" {
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		if meta, err := s.metadataClient.FetchMetadataCtx(ctx, name, ""); err == nil && meta != nil {
			if meta.Description != "" {
				out["summary"], out["summary_source"] = meta.Description, "Open Library"
			}
			if _, has := out["author"]; !has && meta.Author != "" {
				out["author"] = meta.Author
			}
			if meta.Year != "" {
				out["year"] = meta.Year
			}
			if _, has := out["cover_url"]; !has && strings.HasPrefix(meta.CoverURL, "https://") {
				out["cover_url"] = meta.CoverURL
			}
		}
		cancel()
	}
	vols := make([]int, 0, len(owned))
	for v := range owned {
		vols = append(vols, v)
	}
	sort.Ints(vols)
	out["owned_volumes"] = vols
	writeJSON(w, http.StatusOK, out)
}
