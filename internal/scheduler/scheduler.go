// Package scheduler runs periodic background tasks such as wanted-list
// searches, monitored-author checks, and series tracking updates.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/db"
	"github.com/JeremiahM37/librarr/internal/download"
	"github.com/JeremiahM37/librarr/internal/models"
	"github.com/JeremiahM37/librarr/internal/quality"
	"github.com/JeremiahM37/librarr/internal/search"
	"github.com/JeremiahM37/librarr/internal/webhook"
)

// wantedSearcher is the slice of search.Manager the scheduler uses.
type wantedSearcher interface {
	SearchWithAuthor(ctx context.Context, tab, query, author string) ([]models.SearchResult, int64)
}

// wantedDownloader is the slice of download.Manager the scheduler uses. Every
// grab carries the wanted row it serves so the import can link back to it.
type wantedDownloader interface {
	StartAnnasDownloadFor(md5, title string, wantedID int64) (*models.DownloadJob, error)
	StartDirectDownloadFor(fileURL, title, source, sourceID, author string, wantedID int64) (*models.DownloadJob, error)
	StartTorrentDownload(torrentURL, title, savePath, category, expectedInfoHash string) error
}

// Scheduler is the wanted-list loop: for every monitored item it searches,
// runs the item's quality profile over the results, and grabs the best
// acceptable release — a first copy when the item has no file, an upgrade
// when it has one below the cutoff.
type Scheduler struct {
	cfg           *config.Config
	db            *db.DB
	searchMgr     wantedSearcher
	downloadMgr   wantedDownloader
	webhookSender *webhook.Sender
	// ownedVolumes tells which volumes of a series are already shelved
	// (Kavita); nil disables the next-missing-volume logic.
	ownedVolumes ownedVolumesFunc

	// now and sleep are swappable for tests.
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) bool

	mu         sync.Mutex
	running    bool
	lastRun    time.Time
	lastResult string
	itemsFound int
	lastStats  RunStats
	recent     []ItemOutcome
}

// RunStats summarises one pass over the wanted list.
type RunStats struct {
	Scanned   int    `json:"scanned"`
	Skipped   int    `json:"skipped"`  // not due: unmonitored, satisfied, or a grab already in flight
	Searched  int    `json:"searched"` // hit the sources
	Matched   int    `json:"matched"`  // an acceptable release was found
	Grabbed   int    `json:"grabbed"`  // a download was started
	Upgrades  int    `json:"upgrades"` // grabs that replace an existing file
	Linked    int    `json:"linked"`   // rows reconciled to files already in the library
	Errors    int    `json:"errors"`   // grabs that failed to start
	StartedAt string `json:"started_at,omitempty"`
	Duration  string `json:"duration,omitempty"`
}

// ItemOutcome is what happened to one wanted item in a pass (or a manual
// search). It is what the UI shows as "last result".
type ItemOutcome struct {
	WantedID  int64              `json:"wanted_id"`
	Title     string             `json:"title"`
	State     string             `json:"state"`
	Action    string             `json:"action"` // skipped | searched | matched | grabbed | upgrade | error
	Reason    string             `json:"reason"`
	Candidate string             `json:"candidate,omitempty"` // "Title (EPUB, source, score 84)"
	Results   int                `json:"results"`
	Decisions []CandidateSummary `json:"decisions,omitempty"`
	JobID     string             `json:"job_id,omitempty"`
	At        string             `json:"at"`
}

// CandidateSummary explains one search result's fate, for dry runs.
type CandidateSummary struct {
	Title    string  `json:"title"`
	Source   string  `json:"source"`
	Format   string  `json:"format"`
	Score    float64 `json:"score"`
	Accepted bool    `json:"accepted"`
	Upgrade  bool    `json:"upgrade,omitempty"`
	Reason   string  `json:"reason"`
}

// NewScheduler creates a new scheduler.
func NewScheduler(cfg *config.Config, database *db.DB, searchMgr *search.Manager, downloadMgr *download.Manager, ws *webhook.Sender) *Scheduler {
	s := &Scheduler{
		cfg:           cfg,
		db:            database,
		webhookSender: ws,
		now:           time.Now,
		sleep:         sleepCtx,
	}
	if kv := newKavitaVolumes(cfg); kv.enabled() {
		s.ownedVolumes = kv.Owned
	}
	// Typed nils must not become non-nil interfaces.
	if searchMgr != nil {
		s.searchMgr = searchMgr
	}
	if downloadMgr != nil {
		s.downloadMgr = downloadMgr
	}
	return s
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Start begins the scheduling loop. It blocks until ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	if !s.cfg.SchedulerEnabled {
		slog.Info("scheduler disabled")
		return
	}

	interval := time.Duration(s.cfg.SchedulerIntervalHours) * time.Hour
	if interval < time.Hour {
		interval = 24 * time.Hour
	}

	slog.Info("scheduler started", "interval", interval, "auto_download", s.cfg.SchedulerAutoDownload, "min_score", s.cfg.SchedulerMinScore, "auto_upgrade", s.cfg.AutoUpgradeEnabled)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("scheduler stopped")
			return
		case <-ticker.C:
			s.RunCtx(ctx)
		}
	}
}

// Run executes a single scan cycle.
func (s *Scheduler) Run() { s.RunCtx(context.Background()) }

// RunCtx executes a single scan cycle, stopping early when ctx is cancelled.
func (s *Scheduler) RunCtx(ctx context.Context) RunStats {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return RunStats{}
	}
	s.running = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()

	start := s.now()
	stats := RunStats{StartedAt: start.Format(time.RFC3339)}
	slog.Info("scheduler: starting wanted-list scan")

	stats.Linked = s.reconcile()

	wishlist, err := s.db.GetWishlist()
	if err != nil {
		slog.Error("scheduler: failed to get wishlist", "error", err)
		s.mu.Lock()
		s.lastRun = s.now()
		s.lastResult = "error: " + err.Error()
		s.mu.Unlock()
		return stats
	}
	stats.Scanned = len(wishlist)

	delay := time.Duration(s.cfg.SchedulerItemDelaySeconds) * time.Second
	searchedAny := false
	for _, item := range wishlist {
		if ctx.Err() != nil {
			break
		}
		// Only pause between two items that actually hit the sources.
		if searchedAny && delay > 0 && s.itemIsDue(item) {
			if !s.sleep(ctx, delay) {
				break
			}
		}
		outcome := s.processItem(ctx, item, !s.cfg.SchedulerAutoDownload)
		switch outcome.Action {
		case "skipped":
			stats.Skipped++
		case "error":
			stats.Searched++
			stats.Errors++
			searchedAny = true
		default:
			stats.Searched++
			searchedAny = true
			if outcome.Action == "matched" || outcome.Action == "grabbed" || outcome.Action == "upgrade" {
				stats.Matched++
			}
			if outcome.Action == "grabbed" || outcome.Action == "upgrade" {
				stats.Grabbed++
			}
			if outcome.Action == "upgrade" {
				stats.Upgrades++
			}
		}
	}

	stats.Duration = s.now().Sub(start).Round(time.Millisecond).String()
	s.mu.Lock()
	s.lastRun = s.now()
	s.itemsFound = stats.Matched
	s.lastStats = stats
	s.lastResult = fmt.Sprintf("scanned %d items, searched %d, found %d matches, grabbed %d (%d upgrades)",
		stats.Scanned, stats.Searched, stats.Matched, stats.Grabbed, stats.Upgrades)
	s.mu.Unlock()

	slog.Info("scheduler: scan complete", "scanned", stats.Scanned, "searched", stats.Searched, "matched", stats.Matched, "grabbed", stats.Grabbed, "upgrades", stats.Upgrades, "linked", stats.Linked)
	return stats
}

// reconcile links unlinked wanted rows to files that already sit in the
// library — an existing collection, a manual download, or a torrent librarr
// could not tie to the row at grab time. Matching reuses the same ownership
// index the search page uses for its "in library" badge.
func (s *Scheduler) reconcile() int {
	items, err := s.db.GetWishlist()
	if err != nil {
		return 0
	}
	needs := false
	for _, it := range items {
		if it.LibraryItemID == 0 {
			needs = true
			break
		}
	}
	if !needs {
		return 0
	}
	idx, err := s.db.LibraryMatchIndex()
	if err != nil || idx == nil {
		return 0
	}
	linked := 0
	for _, it := range items {
		if it.LibraryItemID != 0 {
			continue
		}
		match, ok := idx.Lookup(it.Title, it.Author, it.MediaType)
		if !ok {
			continue
		}
		if err := s.db.LinkWishlistItem(it.ID, match.ID); err == nil {
			linked++
			slog.Info("scheduler: wanted item linked to existing library file", "wanted_id", it.ID, "title", it.Title, "library_item_id", match.ID)
		}
	}
	return linked
}

// itemIsDue reports whether processItem would search for this item.
func (s *Scheduler) itemIsDue(item models.WishlistItem) bool {
	o := s.skipReason(item)
	return o == ""
}

// skipReason returns why an item is not searched this pass, or "" if it is.
func (s *Scheduler) skipReason(item models.WishlistItem) string {
	if !item.Monitored {
		return "not monitored"
	}
	if item.ActiveJobID != "" {
		if s.activeJobStillRunning(item.ActiveJobID) {
			return "grab in progress (" + item.ActiveJobID + ")"
		}
		// The job is gone or failed: release the row so it can be retried.
		_ = s.db.SetWishlistActiveJob(item.ID, "")
	}
	if item.LibraryItemID == 0 {
		return ""
	}
	profile := s.db.ResolveQualityProfile(item.QualityProfileID, item.MediaType).Profile()
	if !s.cfg.AutoUpgradeEnabled {
		return "has " + strings.ToUpper(item.CurrentFormat) + "; upgrades are disabled"
	}
	if !profile.UpgradesAllowed {
		return "has " + strings.ToUpper(item.CurrentFormat) + "; profile \"" + profile.Name + "\" does not upgrade"
	}
	if profile.CutoffMet(item.CurrentFormat) {
		return "cutoff met (" + strings.ToUpper(item.CurrentFormat) + ")"
	}
	return ""
}

// activeJobStillRunning reports whether an in-flight marker still refers to
// live work. Torrent markers stay until the completion watcher imports the
// torrent; job markers are checked against the job table.
func (s *Scheduler) activeJobStillRunning(ref string) bool {
	if strings.HasPrefix(ref, "torrent:") {
		return true
	}
	job, err := s.db.GetJob(ref)
	if err != nil || job == nil {
		return false
	}
	switch job.Status {
	case "error", "dead_letter", "completed":
		return false
	}
	return true
}

// SearchItem runs the decision for one wanted item on demand. With dryRun the
// chosen release is reported but not grabbed; otherwise it behaves like one
// pass of the scheduler for that item, honouring the auto-download setting
// only insofar as a manual search always grabs.
func (s *Scheduler) SearchItem(ctx context.Context, wantedID int64, dryRun bool) (ItemOutcome, error) {
	item, err := s.db.GetWishlistItem(wantedID)
	if err != nil {
		return ItemOutcome{}, err
	}
	// A manual search ignores "not monitored" and the in-flight marker only
	// if that marker is stale; everything else (cutoff met, upgrades off) is
	// still reported honestly rather than forced.
	forced := *item
	forced.Monitored = true
	return s.processItem(ctx, forced, dryRun), nil
}

func (s *Scheduler) processItem(ctx context.Context, item models.WishlistItem, dryRun bool) ItemOutcome {
	profileRec := s.db.ResolveQualityProfile(item.QualityProfileID, item.MediaType)
	profile := profileRec.Profile()
	out := ItemOutcome{
		WantedID: item.ID,
		Title:    item.Title,
		At:       s.now().Format(time.RFC3339),
		State:    quality.State(profile, item.Monitored, item.ActiveJobID != "", item.LibraryItemID != 0, item.CurrentFormat, s.cfg.AutoUpgradeEnabled),
	}
	// Volumes already on the shelf, for a series-level item (no volume number
	// in the title) the library knows as a numbered series.
	owned, followSeries := s.seriesVolumes(ctx, item)
	if reason := s.skipReason(item); reason != "" && !(followSeries && item.Monitored && item.ActiveJobID == "") {
		out.Action = "skipped"
		out.Reason = reason
		s.remember(out)
		return out
	}

	if s.searchMgr == nil {
		out.Action = "error"
		out.Reason = "search is not available"
		s.record(item.ID, out)
		return out
	}

	results := s.search(ctx, item)
	out.Results = len(results)
	if len(results) == 0 {
		out.Action = "searched"
		out.Reason = "no results"
		s.record(item.ID, out)
		return out
	}

	// Match confidence gates; quality ranks. Releases on the blocklist
	// (rejected after an earlier import, or blocked by hand) never compete.
	// Enabled release profiles and the wanted volume number filter next;
	// preferred words only re-rank releases that already passed the gate.
	profiles, err := s.db.GetReleaseProfiles()
	if err != nil {
		slog.Warn("scheduler: could not load release profiles", "error", err)
	}
	filter := newReleaseFilter(profiles)

	// A followed series skips the volumes already on the shelf and goes for
	// the lowest missing one; the file it has is another volume, so it does
	// not count against the quality profile.
	var seriesBase []string
	currentFormat := item.CurrentFormat
	if followSeries {
		seriesBase, currentFormat = volumeTokens(item.Title), ""
	}
	candVolume := map[int]int{}

	var cands []quality.Candidate
	var below, blocked int
	var rejected []string
	for i, r := range results {
		if r.Score < float64(s.cfg.SchedulerMinScore) {
			below++
			continue
		}
		if s.isBlocklisted(r) {
			blocked++
			continue
		}
		if wrongVolume(item.Title, r.Title) {
			rejected = append(rejected, "wrong volume")
			continue
		}
		if followSeries {
			if v, ok := releaseVolume(seriesBase, r.Title); ok {
				if owned[v] {
					rejected = append(rejected, fmt.Sprintf("volume %d already in the library", v))
					continue
				}
				candVolume[i] = v
			}
		}
		ok, bonus, why := filter.check(r.Title)
		if !ok {
			rejected = append(rejected, why)
			continue
		}
		langBonus, langReject := s.languageDecision(r.Language)
		if langReject != "" {
			rejected = append(rejected, langReject)
			continue
		}
		cands = append(cands, quality.Candidate{Index: i, Format: search.DetectFormat(r), Score: r.Score + bonus + langBonus, Size: r.Size})
	}
	if followSeries {
		before := len(cands)
		cands = keepNextVolume(cands, candVolume)
		if before > 0 && len(cands) == 0 {
			rejected = append([]string{"no missing volume found (unnumbered releases are skipped for a series)"}, rejected...)
		}
	}
	best, decisions := profile.Choose(cands, currentFormat)
	for _, d := range decisions {
		r := results[d.Candidate.Index]
		out.Decisions = append(out.Decisions, CandidateSummary{
			Title: r.Title, Source: r.Source, Format: d.Candidate.Format, Score: r.Score,
			Accepted: d.Decision.Accept, Upgrade: d.Decision.Upgrade, Reason: d.Decision.Reason,
		})
	}
	if best == nil {
		out.Action = "searched"
		out.Reason = summariseRejection(len(results), below, blocked, rejected, decisions, s.cfg.SchedulerMinScore)
		s.record(item.ID, out)
		return out
	}

	// A release the torrent client already holds (409) is never grabbable
	// again: blocklist it and fall back to the next acceptable release, or
	// the item would retry the same one on every scan.
	var chosen models.SearchResult
	var ref string
	var alreadyPresent []string
	for attempt := 0; ; attempt++ {
		chosen = results[best.Candidate.Index]
		if dryRun {
			break
		}
		ref, err = s.startDownload(chosen, item)
		if err == nil || !errors.Is(err, download.ErrTorrentAlreadyPresent) {
			break
		}
		alreadyPresent = append(alreadyPresent, chosen.Title)
		s.blocklistPresent(chosen, err)
		remaining := cands[:0:0]
		for _, c := range cands {
			if c.Index != best.Candidate.Index {
				remaining = append(remaining, c)
			}
		}
		cands = remaining
		best, _ = profile.Choose(cands, currentFormat)
		if best == nil || attempt >= 4 {
			out.Action = "searched"
			out.Reason = fmt.Sprintf("%d results; already in the torrent client: %s", len(results), strings.Join(alreadyPresent, "; "))
			slog.Info("scheduler: every acceptable release is already in the torrent client", "title", item.Title, "releases", len(alreadyPresent))
			s.record(item.ID, out)
			return out
		}
	}
	out.Candidate = fmt.Sprintf("%s (%s, %s, score %.0f)", chosen.Title, strings.ToUpper(best.Candidate.Format), chosen.Source, chosen.Score)
	out.Action = "matched"
	out.Reason = best.Decision.Reason

	slog.Info("scheduler: acceptable release",
		"wanted_id", item.ID, "wishlist_title", item.Title, "result_title", chosen.Title,
		"format", best.Candidate.Format, "score", chosen.Score, "source", chosen.Source,
		"upgrade", best.Decision.Upgrade, "dry_run", dryRun)

	s.notifyMatch(item, chosen, best)

	if dryRun {
		s.record(item.ID, out)
		return out
	}

	if err != nil {
		out.Action = "error"
		out.Reason = "grab failed: " + err.Error()
		slog.Error("scheduler: auto-download failed", "title", item.Title, "error", err)
		s.record(item.ID, out)
		return out
	}
	if ref != "" {
		_ = s.db.SetWishlistActiveJob(item.ID, ref)
		out.JobID = ref
	}
	if best.Decision.Upgrade {
		out.Action = "upgrade"
		out.Reason = "grabbed " + best.Decision.Reason
	} else {
		out.Action = "grabbed"
		out.Reason = "grabbed " + strings.ToUpper(best.Candidate.Format) + " from " + chosen.Source
	}
	s.record(item.ID, out)
	return out
}

// seriesVolumes reports the shelved volumes of a series-level wanted item.
// It follows the series for mangas the library knows, and for books only when
// the library holds at least two numbered volumes, so a single novel wished
// for by title ("Dune") is never turned into "grab Dune 2".
func (s *Scheduler) seriesVolumes(ctx context.Context, item models.WishlistItem) (map[int]bool, bool) {
	if s.ownedVolumes == nil {
		return nil, false
	}
	if _, _, numbered := wantedVolume(item.Title); numbered {
		return nil, false
	}
	owned, ok := s.ownedVolumes(ctx, item.Title, item.MediaType)
	if !ok || (item.MediaType != "manga" && len(owned) < 2) {
		return nil, false
	}
	return owned, true
}

// keepNextVolume narrows the candidates of a followed series to the lowest
// missing volume, so a series is completed in order. An unnumbered release
// (a pack, an omnibus, the first book under its bare title) cannot be told
// apart from volumes already shelved, so it is never grabbed for a series.
func keepNextVolume(cands []quality.Candidate, vol map[int]int) []quality.Candidate {
	lowest := 0
	for _, c := range cands {
		if v, ok := vol[c.Index]; ok && (lowest == 0 || v < lowest) {
			lowest = v
		}
	}
	kept := cands[:0:0]
	if lowest == 0 {
		return kept
	}
	for _, c := range cands {
		if vol[c.Index] == lowest {
			kept = append(kept, c)
		}
	}
	return kept
}

func summariseRejection(total, belowScore, blocked int, rejected []string, decisions []quality.CandidateDecision, minScore int) string {
	var msg string
	if len(decisions) == 0 {
		msg = fmt.Sprintf("%d results, none acceptable", total)
		if len(rejected) > 0 {
			msg += ": " + rejected[0]
		} else if blocked == 0 {
			msg = fmt.Sprintf("%d results, none scored %d or higher", total, minScore)
		}
	} else {
		// Report the reason of the highest-scoring rejected candidate: it is
		// the one a person would have looked at first.
		bestIdx := 0
		for i, d := range decisions {
			if d.Candidate.Score > decisions[bestIdx].Candidate.Score {
				bestIdx = i
			}
		}
		msg = fmt.Sprintf("%d results, none acceptable: %s", total, decisions[bestIdx].Decision.Reason)
	}
	if belowScore > 0 {
		msg += fmt.Sprintf(" (%d below score %d)", belowScore, minScore)
	}
	if blocked > 0 {
		msg += fmt.Sprintf(" (%d blocklisted)", blocked)
	}
	if len(rejected) > 0 {
		msg += fmt.Sprintf(" (%d filtered)", len(rejected))
	}
	return msg
}

// isBlocklisted reports whether any of a release's identifiers is on the
// blocklist: its download URL, magnet/info hash, or Anna's Archive MD5.
// blocklistPresent records a release the torrent client already holds so no
// later scan picks it again.
func (s *Scheduler) blocklistPresent(r models.SearchResult, err error) {
	hash := strings.ToLower(strings.TrimSpace(r.InfoHash))
	var present *download.TorrentAlreadyPresentError
	if errors.As(err, &present) && present.Hash != "" {
		hash = strings.ToLower(present.Hash)
	}
	if _, dbErr := s.db.AddBlocklistEntry(r.Title, r.Source, torrentURL(r), hash, "already in the torrent client"); dbErr != nil {
		slog.Warn("scheduler: could not blocklist a release already in the client", "title", r.Title, "error", dbErr)
	}
}

func (s *Scheduler) isBlocklisted(r models.SearchResult) bool {
	for _, u := range []string{r.DownloadURL, r.EpubURL, r.MagnetURL, download.AnnasBlocklistURL(r.MD5)} {
		if u != "" && s.db.IsBlocklisted(u, "") {
			return true
		}
	}
	if h := strings.ToLower(strings.TrimSpace(r.InfoHash)); h != "" && s.db.IsBlocklisted("", h) {
		return true
	}
	return false
}

func (s *Scheduler) search(ctx context.Context, item models.WishlistItem) []models.SearchResult {
	tab := "main"
	if item.MediaType == "audiobook" {
		tab = "audiobook"
	} else if item.MediaType == "manga" {
		tab = "manga"
	}

	query := item.Title
	if item.Author != "" {
		query = item.Title + " " + item.Author
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	results, _ := s.searchMgr.SearchWithAuthor(ctx, tab, query, item.Author)
	return results
}

func (s *Scheduler) notifyMatch(item models.WishlistItem, chosen models.SearchResult, best *quality.CandidateDecision) {
	if s.webhookSender == nil {
		return
	}
	title := "Scheduler Match: " + item.Title
	if best.Decision.Upgrade {
		title = "Upgrade Available: " + item.Title
	}
	s.webhookSender.Send(webhook.Payload{
		Event:   webhook.EventSchedulerMatch,
		Title:   title,
		Message: fmt.Sprintf("Found '%s' (%s) from %s (score: %.0f) — %s", chosen.Title, strings.ToUpper(best.Candidate.Format), chosen.Source, chosen.Score, best.Decision.Reason),
		Status:  "info",
		Extra: map[string]interface{}{
			"wishlist_title": item.Title,
			"wanted_id":      item.ID,
			"result_title":   chosen.Title,
			"format":         best.Candidate.Format,
			"upgrade":        best.Decision.Upgrade,
			"score":          chosen.Score,
			"source":         chosen.Source,
		},
	})
}

// startDownload dispatches the chosen release to the right client and
// returns the in-flight reference to store on the wanted row ("" when the
// grab cannot be tracked, e.g. a torrent with no known info hash).
func (s *Scheduler) startDownload(result models.SearchResult, item models.WishlistItem) (string, error) {
	if s.downloadMgr == nil {
		return "", errors.New("downloads are not available")
	}
	title := item.Title
	switch {
	case result.MD5 != "":
		job, err := s.downloadMgr.StartAnnasDownloadFor(result.MD5, title, item.ID)
		if err != nil {
			return "", err
		}
		return job.ID, nil
	case isTorrentRelease(result):
		// Torrent releases must reach the torrent client, never the direct
		// downloader: an indexer download link (Prowlarr) serves a .torrent,
		// and the outbound guard rejects the LAN origin that the client path
		// explicitly tolerates. Same URL order and qBittorrent target as the
		// manual grab handler.
		url := torrentURL(result)
		if url == "" {
			return "", errors.New("torrent release has no magnet or download link")
		}
		savePath, category := s.torrentTarget(item.MediaType)
		err := s.downloadMgr.StartTorrentDownload(url, title, savePath, category, result.InfoHash)
		if err != nil {
			var verificationWarning *download.TorrentVerificationWarning
			if errors.As(err, &verificationWarning) {
				slog.Warn("scheduler: torrent accepted; verification pending", "title", title, "warning", err.Error())
			} else {
				return "", err
			}
		}
		return download.TorrentWantedRef(result.InfoHash), nil
	case result.DownloadURL != "" || result.EpubURL != "":
		dlURL := result.DownloadURL
		if dlURL == "" {
			dlURL = result.EpubURL
		}
		job, err := s.downloadMgr.StartDirectDownloadFor(dlURL, title, result.Source, result.SourceID, result.Author, item.ID)
		if err != nil {
			return "", err
		}
		return job.ID, nil
	}
	return "", errors.New("release has no downloadable link")
}

// languageDecision applies the global language preference to a release whose
// language is known: a preferred language earns the bonus; in "require" mode
// any other tagged language is rejected. An untagged release is left alone —
// it may well be in the preferred language.
func (s *Scheduler) languageDecision(code string) (bonus float64, reject string) {
	if code == "" || len(s.cfg.LanguagePreferred) == 0 {
		return 0, ""
	}
	for _, want := range s.cfg.LanguagePreferred {
		if strings.EqualFold(strings.TrimSpace(want), code) {
			return s.cfg.LanguageBonus, ""
		}
	}
	if s.cfg.LanguageMode == "require" {
		return 0, "language " + code + " (preferred: " + strings.Join(s.cfg.LanguagePreferred, ", ") + ")"
	}
	return 0, ""
}

// isTorrentRelease reports whether a release has to go through the torrent
// client, whichever field the indexer driver filled: Prowlarr sets the
// protocol and a download link, Nyaa-style feeds put the magnet in the
// download link, others only carry an info hash.
func isTorrentRelease(r models.SearchResult) bool {
	if r.DownloadProtocol == "torrent" || r.MagnetURL != "" || r.InfoHash != "" {
		return true
	}
	if strings.HasPrefix(strings.ToLower(r.DownloadURL), "magnet:") {
		return true
	}
	switch r.Source {
	case "torrent", "prowlarr_audiobooks", "prowlarr_manga", "nyaa_manga",
		"tpb", "tpb_audiobook", "booktracker", "booktracker_audiobook":
		return true
	}
	return false
}

// torrentURL picks the link handed to the torrent client in the same order as
// the manual grab handler (resolveTorrentURL): the indexer download link, the
// magnet, then a magnet built from the info hash.
func torrentURL(r models.SearchResult) string {
	switch {
	case r.DownloadURL != "":
		return r.DownloadURL
	case r.MagnetURL != "":
		return r.MagnetURL
	case r.InfoHash != "":
		return "magnet:?xt=urn:btih:" + r.InfoHash
	}
	return ""
}

// torrentTarget returns the qBittorrent save path and category for a media
// type, so the completion watcher (which polls per category) picks the
// download up and imports it into the right library.
func (s *Scheduler) torrentTarget(mediaType string) (savePath, category string) {
	switch mediaType {
	case "audiobook":
		return s.cfg.QBAudiobookSavePath, s.cfg.QBAudiobookCategory
	case "manga":
		return s.cfg.QBMangaSavePath, s.cfg.QBMangaCategory
	}
	return s.cfg.QBSavePath, s.cfg.QBCategory
}

// record persists the outcome on the row and remembers it for the status API.
func (s *Scheduler) record(wantedID int64, out ItemOutcome) {
	line := out.Reason
	if out.Candidate != "" && (out.Action == "matched" || out.Action == "grabbed" || out.Action == "upgrade") {
		line = out.Reason + ": " + out.Candidate
	}
	_ = s.db.RecordWishlistSearch(wantedID, line)
	s.remember(out)
}

func (s *Scheduler) remember(out ItemOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recent = append(s.recent, out)
	if len(s.recent) > 50 {
		s.recent = s.recent[len(s.recent)-50:]
	}
}

// Status returns the current scheduler status.
func (s *Scheduler) Status() map[string]interface{} {
	s.mu.Lock()
	defer s.mu.Unlock()

	status := map[string]interface{}{
		"enabled":            s.cfg.SchedulerEnabled,
		"interval_hours":     s.cfg.SchedulerIntervalHours,
		"auto_download":      s.cfg.SchedulerAutoDownload,
		"min_score":          s.cfg.SchedulerMinScore,
		"item_delay_seconds": s.cfg.SchedulerItemDelaySeconds,
		"auto_upgrade":       s.cfg.AutoUpgradeEnabled,
		"keep_old_files":     s.cfg.UpgradeKeepOldFiles,
		"running":            s.running,
		"items_found":        s.itemsFound,
	}

	if !s.lastRun.IsZero() {
		status["last_run"] = s.lastRun.Format(time.RFC3339)
		status["last_result"] = s.lastResult
		status["last_stats"] = s.lastStats
	}
	recent := make([]ItemOutcome, len(s.recent))
	copy(recent, s.recent)
	// Newest first, without the per-candidate detail (that is for dry runs).
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}
	for i := range recent {
		recent[i].Decisions = nil
	}
	if len(recent) > 20 {
		recent = recent[:20]
	}
	status["recent"] = recent
	return status
}
