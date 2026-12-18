package search

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/models"
)

// Prowlarr searches via the Prowlarr API for torrent indexers.
type Prowlarr struct {
	cfg    *config.Config
	client *http.Client
	tab    string // "main", "audiobook", or "manga"
}

// NewProwlarr creates a Prowlarr searcher for the given tab.
func NewProwlarr(cfg *config.Config, client *http.Client, tab string) *Prowlarr {
	return &Prowlarr{cfg: cfg, client: client, tab: tab}
}

func (p *Prowlarr) Name() string {
	switch p.tab {
	case "audiobook":
		return "prowlarr_audiobooks"
	case "manga":
		return "prowlarr_manga"
	default:
		return "prowlarr"
	}
}

func (p *Prowlarr) Label() string {
	switch p.tab {
	case "audiobook":
		return "Prowlarr (Audiobooks)"
	case "manga":
		return "Prowlarr (Manga)"
	default:
		return "Prowlarr"
	}
}

func (p *Prowlarr) Enabled() bool        { return p.cfg.HasProwlarr() }
func (p *Prowlarr) SearchTab() string    { return p.tab }
func (p *Prowlarr) DownloadType() string { return "torrent" }

func (p *Prowlarr) Search(ctx context.Context, query string) ([]models.SearchResult, error) {
	categories := p.categoriesForTab()
	var allResults []models.SearchResult
	seenHashes := make(map[string]bool)

	// Variants run side by side: one after the other, the second one often
	// ran out of the search deadline ("context canceled").
	variants := p.searchVariants(query, categories)
	type answer struct {
		results []models.SearchResult
		err     error
	}
	answers := make([]answer, len(variants))
	var wg sync.WaitGroup
	for i, v := range variants {
		wg.Add(1)
		go func(i int, v prowlarrSearchParams) {
			defer wg.Done()
			answers[i].results, answers[i].err = p.searchOnce(ctx, v)
		}(i, v)
	}
	wg.Wait()

	var lastErr error
	succeeded := 0
	for _, a := range answers {
		results, err := a.results, a.err
		if err != nil {
			slog.Warn("prowlarr search variant failed", "tab", p.tab, "error", err)
			lastErr = err
			continue
		}
		succeeded++
		for _, r := range results {
			if r.InfoHash != "" {
				if seenHashes[r.InfoHash] {
					continue
				}
				seenHashes[r.InfoHash] = true
			}
			allResults = append(allResults, r)
		}
	}

	// A variant that fails is tolerated as long as another one answered; when
	// every variant failed, the caller must see the error rather than an empty
	// success (which hid Prowlarr outages behind "0 results" and kept the
	// source marked healthy).
	if succeeded == 0 && lastErr != nil {
		return nil, lastErr
	}
	return allResults, nil
}

func (p *Prowlarr) categoriesForTab() []string {
	switch p.tab {
	case "audiobook":
		return []string{"3030"}
	case "manga":
		// 7000 (Books) as well: indexers that only tag the parent category
		// (YggTorrent, for one) would otherwise never show up on this tab.
		return []string{"7000", "7020", "7030"}
	default:
		return []string{"7000", "7020"}
	}
}

type prowlarrSearchParams struct {
	query      string
	categories []string
	limit      int
}

func (p *Prowlarr) searchVariants(query string, categories []string) []prowlarrSearchParams {
	switch p.tab {
	case "audiobook":
		return []prowlarrSearchParams{
			{query: query, categories: categories, limit: 50},
			{query: query + " audiobook", categories: nil, limit: 30},
		}
	case "manga":
		return []prowlarrSearchParams{
			{query: query, categories: categories, limit: 50},
			{query: query + " manga", categories: nil, limit: 30},
		}
	default:
		return []prowlarrSearchParams{
			{query: query, categories: categories, limit: 50},
		}
	}
}

// prowlarrQuickEmpty is how fast an empty answer has to come back to be
// suspicious: Prowlarr answers at once, before slow indexers reply, on the
// first query for a term, and has the results a few seconds later.
const prowlarrQuickEmpty = 3 * time.Second

// searchOnce runs one variant and asks again, once, when Prowlarr answered
// "nothing" suspiciously fast.
func (p *Prowlarr) searchOnce(ctx context.Context, params prowlarrSearchParams) ([]models.SearchResult, error) {
	start := time.Now()
	results, err := p.doSearch(ctx, params)
	if err != nil || len(results) > 0 || time.Since(start) > prowlarrQuickEmpty {
		return results, err
	}
	select {
	case <-ctx.Done():
		return results, nil
	case <-time.After(2 * time.Second):
	}
	if again, err := p.doSearch(ctx, params); err == nil {
		return again, nil
	}
	return results, nil
}

func (p *Prowlarr) doSearch(ctx context.Context, params prowlarrSearchParams) ([]models.SearchResult, error) {
	url := fmt.Sprintf("%s/api/v1/search", p.cfg.ProwlarrURL)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}

	q := req.URL.Query()
	q.Set("query", params.query)
	q.Set("type", "search")
	q.Set("limit", fmt.Sprintf("%d", params.limit))
	for _, cat := range params.categories {
		q.Add("categories", cat)
	}
	req.URL.RawQuery = q.Encode()
	req.Header.Set("X-Api-Key", p.cfg.ProwlarrAPIKey)

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("prowlarr HTTP %d", resp.StatusCode)
	}

	// Read body first so we can diagnose HTML error pages (which happen when
	// the user's API key is wrong, a reverse proxy is intercepting the request,
	// or Prowlarr is starting up and serving a placeholder page).
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read prowlarr response: %w", err)
	}

	trimmed := strings.TrimSpace(string(bodyBytes))
	if strings.HasPrefix(trimmed, "<") {
		ct := resp.Header.Get("Content-Type")
		preview := trimmed
		if len(preview) > 200 {
			preview = preview[:200]
		}
		return nil, fmt.Errorf("prowlarr returned HTML instead of JSON (content-type=%q, likely wrong API key or reverse proxy issue): %s", ct, preview)
	}

	var items []prowlarrItem
	if err := json.Unmarshal(bodyBytes, &items); err != nil {
		return nil, fmt.Errorf("decode prowlarr response: %w", err)
	}

	var results []models.SearchResult
	for _, item := range items {
		if p.offTopicForTab(item) {
			continue
		}
		if p.tab != "audiobook" && LooksLikeVideo(item.Title) {
			continue
		}
		source := "torrent"
		if p.tab == "audiobook" {
			source = "prowlarr_audiobooks"
		} else if p.tab == "manga" {
			source = "prowlarr_manga"
		}

		// Detect NZB vs torrent based on download URL.
		protocol := "torrent"
		if isNZBURL(item.DownloadURL) || item.Protocol == "usenet" {
			protocol = "nzb"
		}

		results = append(results, models.SearchResult{
			Source:           source,
			Title:            item.Title,
			Size:             item.Size,
			SizeHuman:        HumanSize(item.Size),
			Seeders:          item.Seeders,
			Leechers:         item.Leechers,
			Indexer:          item.Indexer,
			DownloadURL:      item.DownloadURL,
			MagnetURL:        item.MagnetURL,
			InfoHash:         item.InfoHash,
			GUID:             item.GUID,
			DownloadProtocol: protocol,
			Category:         item.categoryLabel(),
			Format:           extractFormatFromTitle(item.Title),
		})
	}

	return results, nil
}

type prowlarrItem struct {
	Title       string `json:"title"`
	Size        int64  `json:"size"`
	Seeders     int    `json:"seeders"`
	Leechers    int    `json:"leechers"`
	Indexer     string `json:"indexer"`
	DownloadURL string `json:"downloadUrl"`
	MagnetURL   string `json:"magnetUrl"`
	InfoHash    string `json:"infoHash"`
	GUID        string `json:"guid"`
	Protocol    string `json:"protocol"`
	Categories  []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"categories"`
}

// categoryLabel joins the named indexer categories of a release ("Books/EBook,
// Movies/Foreign"). Indexer-specific categories come without a name and a
// six-digit id: they are only shown when nothing else names the release.
func (item prowlarrItem) categoryLabel() string {
	var names, ids []string
	for _, c := range item.Categories {
		switch {
		case c.Name != "":
			names = append(names, c.Name)
		case c.ID != 0:
			ids = append(ids, strconv.Itoa(c.ID))
		}
	}
	if len(names) > 0 {
		return strings.Join(names, ", ")
	}
	return strings.Join(ids, ", ")
}

// offTopicForTab reports whether the indexer explicitly files a release under
// a group that cannot belong on this tab (a film or a TV episode on the books
// or manga tab, a game on the audiobook tab). Public indexers ignore the
// category filter Prowlarr sends, so the check has to happen here. A release
// with a book category, or with only indexer-specific categories, is kept.
func (p *Prowlarr) offTopicForTab(item prowlarrItem) bool {
	wanted := func(id int) bool {
		if p.tab == "audiobook" {
			return id >= 3000 && id < 4000 || id >= 7000 && id < 8000
		}
		return id >= 7000 && id < 8000
	}
	known, off := false, false
	for _, c := range item.Categories {
		if c.ID < 1000 || c.ID >= 8000 {
			continue // indexer-specific or unknown: says nothing
		}
		known = true
		if wanted(c.ID) {
			return false
		}
		off = true
	}
	return known && off
}

// isNZBURL checks if a URL points to an NZB download.
func isNZBURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasSuffix(lower, ".nzb") ||
		strings.Contains(lower, "/nzb/") ||
		strings.Contains(lower, "nzb?") ||
		strings.Contains(lower, "&t=get&") // newznab API pattern
}

// HumanSize converts bytes to a human-readable string.
func HumanSize(b int64) string {
	if b == 0 {
		return "0 B"
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	units := []string{"KB", "MB", "GB", "TB"}
	return fmt.Sprintf("%.1f %s", float64(b)/float64(div), units[exp])
}
