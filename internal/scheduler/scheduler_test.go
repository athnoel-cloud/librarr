package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
	"github.com/JeremiahM37/librarr/internal/db"
	"github.com/JeremiahM37/librarr/internal/download"
	"github.com/JeremiahM37/librarr/internal/models"
	"github.com/JeremiahM37/librarr/internal/quality"
	"github.com/JeremiahM37/librarr/internal/webhook"
)

// fakeSearcher returns canned results per query substring and counts calls.
type fakeSearcher struct {
	mu      sync.Mutex
	results map[string][]models.SearchResult // keyed by wishlist title
	calls   []string
}

func (f *fakeSearcher) SearchWithAuthor(_ context.Context, tab, query, author string) ([]models.SearchResult, int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, tab+"|"+query+"|"+author)
	for title, rs := range f.results {
		if strings.Contains(query, title) {
			return rs, 0
		}
	}
	return nil, 0
}

func (f *fakeSearcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type grab struct {
	kind     string
	url      string
	title    string
	wantedID int64
	hash     string
	savePath string
	category string
}

// fakeDownloader records grabs and can be made to fail. Like the real
// manager it persists the job row before returning, which is what lets the
// scheduler tell an in-flight grab from a cleared one.
type fakeDownloader struct {
	mu    sync.Mutex
	db    *db.DB
	grabs []grab
	fail  error
	seq   int
	// present lists torrent URLs the fake client already holds (HTTP 409).
	present map[string]bool
}

func (f *fakeDownloader) StartAnnasDownloadFor(md5, title string, wantedID int64) (*models.DownloadJob, error) {
	return f.job("annas", md5, title, wantedID)
}

func (f *fakeDownloader) StartDirectDownloadFor(fileURL, title, _, _, _ string, wantedID int64) (*models.DownloadJob, error) {
	return f.job("direct", fileURL, title, wantedID)
}

func (f *fakeDownloader) StartTorrentDownload(torrentURL, title, savePath, category, expectedInfoHash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.present[torrentURL] {
		return &download.TorrentAlreadyPresentError{Hash: expectedInfoHash}
	}
	f.grabs = append(f.grabs, grab{kind: "torrent", url: torrentURL, title: title, hash: expectedInfoHash, savePath: savePath, category: category})
	return nil
}

func (f *fakeDownloader) job(kind, url, title string, wantedID int64) (*models.DownloadJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	f.seq++
	f.grabs = append(f.grabs, grab{kind: kind, url: url, title: title, wantedID: wantedID})
	job := &models.DownloadJob{ID: "job-" + itoa(int64(f.seq)), Title: title, WantedID: wantedID, Status: "downloading"}
	if f.db != nil {
		_ = f.db.SaveJob(job)
	}
	return job, nil
}

func (f *fakeDownloader) last() grab {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.grabs) == 0 {
		return grab{}
	}
	return f.grabs[len(f.grabs)-1]
}

func (f *fakeDownloader) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.grabs)
}

type schedFixture struct {
	t     *testing.T
	cfg   *config.Config
	db    *db.DB
	s     *Scheduler
	srch  *fakeSearcher
	dl    *fakeDownloader
	slept []time.Duration
}

func newSchedFixture(t *testing.T) *schedFixture {
	t.Helper()
	f := &schedFixture{t: t}
	f.cfg = &config.Config{
		SchedulerEnabled:          true,
		SchedulerAutoDownload:     true,
		SchedulerMinScore:         70,
		SchedulerItemDelaySeconds: 5,
		AutoUpgradeEnabled:        true,
	}
	f.db = newTestDB(t)
	f.srch = &fakeSearcher{results: map[string][]models.SearchResult{}}
	f.dl = &fakeDownloader{db: f.db}
	f.s = NewScheduler(f.cfg, f.db, nil, nil, webhook.NewSender())
	f.s.searchMgr = f.srch
	f.s.downloadMgr = f.dl
	f.s.sleep = func(_ context.Context, d time.Duration) bool { f.slept = append(f.slept, d); return true }
	return f
}

func (f *schedFixture) want(title, author, mediaType string) int64 {
	id, err := f.db.AddWishlistItem(title, author, mediaType)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *schedFixture) item(id int64) models.WishlistItem {
	it, err := f.db.GetWishlistItem(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return *it
}

// addFile puts a library row with a real file behind a wanted item.
func (f *schedFixture) addFile(wantedID int64, title, format string) int64 {
	dir := f.t.TempDir()
	path := filepath.Join(dir, title+"."+format)
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	itemID, err := f.db.AddItem(&models.LibraryItem{Title: title, FilePath: path, FileFormat: format, MediaType: "ebook"})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.SatisfyWishlistItem(wantedID, itemID); err != nil {
		f.t.Fatal(err)
	}
	return itemID
}

func res(title, source, format string, score float64, url string) models.SearchResult {
	return models.SearchResult{Title: title, Source: source, Format: format, Score: score, DownloadURL: url}
}

func TestNewScheduler_TypedNilsStayNil(t *testing.T) {
	s := NewScheduler(&config.Config{}, newTestDB(t), nil, nil, nil)
	if s.searchMgr != nil || s.downloadMgr != nil {
		t.Fatal("nil managers must not become non-nil interfaces")
	}
	out, err := s.SearchItem(context.Background(), 1, true)
	if err == nil {
		t.Fatalf("missing item should error, got %+v", out)
	}
}

func TestRun_GrabsMissingItemWithBestFormat(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Dune", "Frank Herbert", "ebook")
	f.srch.results["Dune"] = []models.SearchResult{
		res("Dune [PDF]", "src", "pdf", 95, "http://x/dune.pdf"),
		res("Dune", "src", "epub", 80, "http://x/dune.epub"),
		res("Dune deluxe", "src", "cbz", 99, "http://x/dune.cbz"), // not in profile
		res("Dune lowscore", "src", "epub", 10, "http://x/low.epub"),
	}

	stats := f.s.RunCtx(context.Background())
	if stats.Scanned != 1 || stats.Searched != 1 || stats.Matched != 1 || stats.Grabbed != 1 || stats.Upgrades != 0 {
		t.Fatalf("stats: %+v", stats)
	}
	g := f.dl.last()
	if g.kind != "direct" || g.url != "http://x/dune.epub" || g.wantedID != id {
		t.Fatalf("grabbed %+v, want the epub for wanted %d", g, id)
	}
	it := f.item(id)
	if it.ActiveJobID != "job-1" || !strings.Contains(it.LastResult, "grabbed EPUB") || it.LastSearched.IsZero() {
		t.Fatalf("row after grab: %+v", it)
	}
	if len(f.slept) != 0 {
		t.Fatalf("a single item must not sleep, slept %v", f.slept)
	}

	// Second pass: the grab is in flight, so it is skipped without searching.
	before := f.srch.callCount()
	stats = f.s.RunCtx(context.Background())
	if stats.Skipped != 1 || f.srch.callCount() != before {
		t.Fatalf("in-flight item should be skipped: %+v (calls %d->%d)", stats, before, f.srch.callCount())
	}
}

func TestRun_UpgradesOnlyBelowCutoff(t *testing.T) {
	f := newSchedFixture(t)
	pdfID := f.want("Have PDF", "", "ebook")
	f.addFile(pdfID, "Have PDF", "pdf")
	epubID := f.want("Have EPUB", "", "ebook")
	f.addFile(epubID, "Have EPUB", "epub")
	mobiID := f.want("Have MOBI", "", "ebook")
	f.addFile(mobiID, "Have MOBI", "mobi")

	f.srch.results["Have PDF"] = []models.SearchResult{res("Have PDF", "s", "epub", 90, "http://x/a.epub")}
	f.srch.results["Have EPUB"] = []models.SearchResult{res("Have EPUB", "s", "azw3", 90, "http://x/b.azw3")}
	f.srch.results["Have MOBI"] = []models.SearchResult{res("Have MOBI", "s", "pdf", 90, "http://x/c.pdf")}

	stats := f.s.RunCtx(context.Background())
	if stats.Scanned != 3 || stats.Searched != 2 || stats.Skipped != 1 || stats.Grabbed != 1 || stats.Upgrades != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if g := f.dl.last(); g.wantedID != pdfID || g.url != "http://x/a.epub" {
		t.Fatalf("expected PDF→EPUB upgrade grab, got %+v", g)
	}
	// The EPUB item is skipped (cutoff met) — it is not even searched.
	if it := f.item(epubID); !it.LastSearched.IsZero() || it.LastResult != "" {
		t.Fatalf("epub item should be skipped for cutoff, not searched: %+v", it)
	}
	skippedReason := ""
	for _, o := range f.s.Status()["recent"].([]ItemOutcome) {
		if o.WantedID == epubID {
			skippedReason = o.Reason
		}
	}
	if !strings.Contains(skippedReason, "cutoff met") {
		t.Fatalf("skip reason should mention the cutoff, got %q", skippedReason)
	}
	if it := f.item(mobiID); !strings.Contains(it.LastResult, "not an upgrade") {
		t.Fatalf("mobi item: PDF offered must be rejected as not an upgrade, got %q", it.LastResult)
	}
	// Two items were actually searched, so exactly one polite pause.
	if len(f.slept) != 1 || f.slept[0] != 5*time.Second {
		t.Fatalf("expected one 5s pause between searched items, got %v", f.slept)
	}
}

func TestRun_GlobalUpgradeSwitchAndProfileFlag(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Locked", "", "ebook")
	f.addFile(id, "Locked", "pdf")
	f.srch.results["Locked"] = []models.SearchResult{res("Locked", "s", "epub", 90, "http://x/l.epub")}

	f.cfg.AutoUpgradeEnabled = false
	stats := f.s.RunCtx(context.Background())
	if stats.Skipped != 1 || f.dl.count() != 0 {
		t.Fatalf("global switch off must skip: %+v grabs=%d", stats, f.dl.count())
	}

	f.cfg.AutoUpgradeEnabled = true
	// Custom profile with upgrades off.
	pid, _ := f.db.CreateQualityProfile(&db.QualityProfile{Name: "No upgrades", FormatRanking: []string{"epub", "pdf"}, UpgradeAllowed: false})
	_ = f.db.UpdateWishlistItem(id, nil, &pid)
	stats = f.s.RunCtx(context.Background())
	if stats.Skipped != 1 || f.dl.count() != 0 {
		t.Fatalf("profile with upgrades off must skip: %+v", stats)
	}

	// Default profile again: upgrade happens.
	zero := int64(0)
	_ = f.db.UpdateWishlistItem(id, nil, &zero)
	stats = f.s.RunCtx(context.Background())
	if stats.Upgrades != 1 || f.dl.count() != 1 {
		t.Fatalf("default profile should upgrade: %+v", stats)
	}
}

func TestRun_UnmonitoredAndAutoDownloadOff(t *testing.T) {
	f := newSchedFixture(t)
	off := false
	unmon := f.want("Ignored", "", "ebook")
	_ = f.db.UpdateWishlistItem(unmon, &off, nil)
	id := f.want("Manual", "", "ebook")
	f.srch.results["Manual"] = []models.SearchResult{res("Manual", "s", "epub", 90, "http://x/m.epub")}

	f.cfg.SchedulerAutoDownload = false
	stats := f.s.RunCtx(context.Background())
	if stats.Skipped != 1 || stats.Matched != 1 || stats.Grabbed != 0 || f.dl.count() != 0 {
		t.Fatalf("auto-download off: %+v", stats)
	}
	it := f.item(id)
	if it.ActiveJobID != "" || !strings.Contains(it.LastResult, "Manual (EPUB") {
		t.Fatalf("matched-but-not-grabbed row: %+v", it)
	}
	if !strings.Contains(f.item(unmon).LastResult+"|", "|") { // never searched: last_result stays empty
		t.Fatal("unreachable")
	}
	if f.item(unmon).LastResult != "" {
		t.Fatalf("unmonitored item must not be searched, got %q", f.item(unmon).LastResult)
	}
}

func TestRun_NoResultsAndBelowScore(t *testing.T) {
	f := newSchedFixture(t)
	none := f.want("Nothing", "", "ebook")
	low := f.want("Weak", "", "ebook")
	f.srch.results["Weak"] = []models.SearchResult{res("Weak", "s", "epub", 40, "http://x/w.epub")}
	stats := f.s.RunCtx(context.Background())
	if stats.Searched != 2 || stats.Matched != 0 {
		t.Fatalf("stats: %+v", stats)
	}
	if f.item(none).LastResult != "no results" {
		t.Fatalf("no-results row: %q", f.item(none).LastResult)
	}
	if got := f.item(low).LastResult; !strings.Contains(got, "none scored 70") {
		t.Fatalf("below-score row: %q", got)
	}
}

func TestRun_UnknownFormatIsNeverGrabbed(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Mystery", "", "ebook")
	f.srch.results["Mystery"] = []models.SearchResult{
		{Title: "Mystery retail", Source: "prowlarr", Score: 95, MagnetURL: "magnet:?xt=urn:btih:abc"},
	}
	f.s.RunCtx(context.Background())
	if f.dl.count() != 0 {
		t.Fatal("a release with no detectable format must not be grabbed automatically")
	}
	if got := f.item(id).LastResult; !strings.Contains(got, "no format detected") {
		t.Fatalf("reason: %q", got)
	}
	// Format in the title is enough.
	f.srch.results["Mystery"] = []models.SearchResult{
		{Title: "Mystery retail [EPUB]", Source: "prowlarr", Score: 95, MagnetURL: "magnet:?xt=urn:btih:ABCDEF", InfoHash: "ABCDEF"},
	}
	f.s.RunCtx(context.Background())
	if g := f.dl.last(); g.kind != "torrent" || g.hash != "ABCDEF" {
		t.Fatalf("expected torrent grab, got %+v", g)
	}
	if it := f.item(id); it.ActiveJobID != "torrent:abcdef" {
		t.Fatalf("torrent grab should be tracked by hash: %+v", it)
	}
}

func TestRun_GrabFailureIsReportedAndRetriedNextPass(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Flaky", "", "ebook")
	f.srch.results["Flaky"] = []models.SearchResult{res("Flaky", "s", "epub", 90, "http://x/f.epub")}
	f.dl.fail = errors.New("client down")
	stats := f.s.RunCtx(context.Background())
	if stats.Errors != 1 || stats.Grabbed != 0 {
		t.Fatalf("stats: %+v", stats)
	}
	if it := f.item(id); it.ActiveJobID != "" || !strings.Contains(it.LastResult, "grab failed: client down") {
		t.Fatalf("row: %+v", it)
	}
	f.dl.fail = nil
	stats = f.s.RunCtx(context.Background())
	if stats.Grabbed != 1 {
		t.Fatalf("should retry next pass: %+v", stats)
	}
}

func TestRun_StaleJobMarkerIsReleased(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Stale", "", "ebook")
	f.srch.results["Stale"] = []models.SearchResult{res("Stale", "s", "epub", 90, "http://x/s.epub")}
	// A marker pointing at a dead-lettered job must not block forever.
	_ = f.db.SaveJob(&models.DownloadJob{ID: "dead", Status: "dead_letter", WantedID: id})
	_ = f.db.SetWishlistActiveJob(id, "dead")
	stats := f.s.RunCtx(context.Background())
	if stats.Grabbed != 1 {
		t.Fatalf("dead job marker should be released and the item regrabbed: %+v", stats)
	}
	// A marker for a job that still runs blocks.
	_ = f.db.SaveJob(&models.DownloadJob{ID: "live", Status: "downloading", WantedID: id})
	_ = f.db.SetWishlistActiveJob(id, "live")
	stats = f.s.RunCtx(context.Background())
	if stats.Skipped != 1 {
		t.Fatalf("live job marker should block: %+v", stats)
	}
	// A torrent marker blocks until the watcher clears it.
	_ = f.db.SetWishlistActiveJob(id, "torrent:abc")
	if stats = f.s.RunCtx(context.Background()); stats.Skipped != 1 {
		t.Fatalf("torrent marker should block: %+v", stats)
	}
}

func TestRun_ReconcileLinksExistingLibraryFiles(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Already Here", "Some Author", "ebook")
	path := filepath.Join(t.TempDir(), "here.epub")
	_ = os.WriteFile(path, []byte("x"), 0o644)
	itemID, _ := f.db.AddItem(&models.LibraryItem{Title: "Already Here", Author: "Some Author", FilePath: path, FileFormat: "epub", MediaType: "ebook"})
	f.srch.results["Already Here"] = []models.SearchResult{res("Already Here", "s", "epub", 99, "http://x/h.epub")}

	stats := f.s.RunCtx(context.Background())
	if stats.Linked != 1 || stats.Grabbed != 0 || stats.Skipped != 1 {
		t.Fatalf("existing file should be linked, not regrabbed: %+v", stats)
	}
	if it := f.item(id); it.LibraryItemID != itemID || it.CurrentFormat != "epub" {
		t.Fatalf("row: %+v", it)
	}
	// Wrong author does not link.
	other := f.want("Already Here", "Different Person", "ebook")
	f.s.RunCtx(context.Background())
	if it := f.item(other); it.LibraryItemID != 0 {
		t.Fatalf("author mismatch must not link: %+v", it)
	}
}

func TestSearchItem_DryRunExplainsEveryCandidate(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Explain", "", "ebook")
	f.addFile(id, "Explain", "mobi")
	f.srch.results["Explain"] = []models.SearchResult{
		res("Explain", "a", "epub", 90, "http://x/1.epub"),
		res("Explain", "b", "pdf", 95, "http://x/2.pdf"),
		res("Explain", "c", "mobi", 85, "http://x/3.mobi"),
	}
	out, err := f.s.SearchItem(context.Background(), id, true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Action != "matched" || !strings.Contains(out.Candidate, "EPUB") || len(out.Decisions) != 3 || f.dl.count() != 0 {
		t.Fatalf("dry run: %+v", out)
	}
	byFormat := map[string]CandidateSummary{}
	for _, d := range out.Decisions {
		byFormat[d.Format] = d
	}
	if !byFormat["epub"].Accepted || !byFormat["epub"].Upgrade {
		t.Fatalf("epub should be an accepted upgrade: %+v", byFormat["epub"])
	}
	if byFormat["pdf"].Accepted || !strings.Contains(byFormat["pdf"].Reason, "not an upgrade") {
		t.Fatalf("pdf: %+v", byFormat["pdf"])
	}
	if byFormat["mobi"].Accepted {
		t.Fatalf("same format is not an upgrade: %+v", byFormat["mobi"])
	}
	if out.State != quality.StateUpgrade {
		t.Fatalf("state = %q", out.State)
	}

	// Manual search of an unmonitored item still works (forced), and a real
	// (non-dry) manual search grabs even when auto-download is off.
	off := false
	_ = f.db.UpdateWishlistItem(id, &off, nil)
	f.cfg.SchedulerAutoDownload = false
	out, _ = f.s.SearchItem(context.Background(), id, false)
	if out.Action != "upgrade" || f.dl.count() != 1 || f.dl.last().wantedID != id {
		t.Fatalf("manual search should grab: %+v", out)
	}
	// Recent outcomes surface in Status without the per-candidate detail.
	st := f.s.Status()
	recent := st["recent"].([]ItemOutcome)
	if len(recent) == 0 || recent[0].WantedID != id || recent[0].Decisions != nil {
		t.Fatalf("status recent: %+v", recent)
	}
}

func TestRunCtx_StopsOnCancel(t *testing.T) {
	f := newSchedFixture(t)
	for _, n := range []string{"A1", "A2", "A3"} {
		f.want(n, "", "ebook")
		f.srch.results[n] = []models.SearchResult{res(n, "s", "epub", 90, "http://x/"+n)}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.s.sleep = func(_ context.Context, _ time.Duration) bool { cancel(); return false }
	stats := f.s.RunCtx(ctx)
	if stats.Searched != 1 || f.dl.count() != 1 {
		t.Fatalf("cancel during the pause should stop the pass: %+v", stats)
	}
}

func TestRun_DoesNotOverlap(t *testing.T) {
	f := newSchedFixture(t)
	f.s.mu.Lock()
	f.s.running = true
	f.s.mu.Unlock()
	if stats := f.s.RunCtx(context.Background()); stats.Scanned != 0 {
		t.Fatalf("second concurrent run must be a no-op, got %+v", stats)
	}
}

func TestRun_BlocklistedReleasesNeverCompete(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Blocked", "", "ebook")
	f.srch.results["Blocked"] = []models.SearchResult{
		res("Blocked", "s", "epub", 95, "http://x/bad.epub"),
		res("Blocked", "s", "pdf", 90, "http://x/ok.pdf"),
	}
	_, _ = f.db.AddBlocklistEntry("Blocked", "s", "http://x/bad.epub", "", "wanted: delivered PDF again")
	f.s.RunCtx(context.Background())
	if g := f.dl.last(); g.url != "http://x/ok.pdf" {
		t.Fatalf("blocklisted epub must be skipped in favour of the pdf, got %+v", g)
	}
	// Everything blocklisted: the reason says so.
	_ = f.db.SetWishlistActiveJob(id, "")
	_, _ = f.db.AddBlocklistEntry("Blocked", "s", "http://x/ok.pdf", "", "manual")
	f.s.RunCtx(context.Background())
	if got := f.item(id).LastResult; !strings.Contains(got, "2 blocklisted") {
		t.Fatalf("reason should count blocklisted releases, got %q", got)
	}
	// Info hash and Anna's MD5 keys are honoured too.
	hid := f.want("Hashed", "", "ebook")
	f.srch.results["Hashed"] = []models.SearchResult{
		{Title: "Hashed [EPUB]", Source: "p", Score: 95, MagnetURL: "magnet:?xt=urn:btih:FEED", InfoHash: "FEED"},
		{Title: "Hashed", Source: "annas", Format: "epub", Score: 80, MD5: "ABC"},
	}
	_, _ = f.db.AddBlocklistEntry("Hashed", "p", "", "feed", "manual")
	_, _ = f.db.AddBlocklistEntry("Hashed", "annas", "annas:md5:abc", "", "manual")
	before := f.dl.count()
	f.s.RunCtx(context.Background())
	if f.dl.count() != before {
		t.Fatalf("hash/md5 blocklist entries ignored: %+v", f.dl.last())
	}
	if got := f.item(hid).LastResult; !strings.Contains(got, "2 blocklisted") {
		t.Fatalf("reason: %q", got)
	}
}

func TestRun_ReleaseProfilesFilterAndRank(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Le Seigneur des Anneaux", "Tolkien", "ebook")
	f.srch.results["Le Seigneur des Anneaux"] = []models.SearchResult{
		res("Le Seigneur des Anneaux [ENGLISH]", "s", "epub", 95, "http://x/en.epub"),
		res("Le Seigneur des Anneaux FRENCH sample", "s", "epub", 92, "http://x/sample.epub"),
		res("Le Seigneur des Anneaux FRENCH", "s", "epub", 80, "http://x/fr.epub"),
		res("Le Seigneur des Anneaux FRENCH retail", "s", "epub", 75, "http://x/fr-retail.epub"),
	}
	if _, err := f.db.CreateReleaseProfile(&db.ReleaseProfile{
		Name: "French", Enabled: true,
		MustContain: []string{"french"}, MustNotContain: []string{"sample"},
		Preferred: []db.PreferredWord{{Word: "retail", Score: 10}},
	}); err != nil {
		t.Fatal(err)
	}
	// A disabled profile is ignored.
	_, _ = f.db.CreateReleaseProfile(&db.ReleaseProfile{Name: "Off", MustNotContain: []string{"retail"}})

	f.s.RunCtx(context.Background())
	if g := f.dl.last(); g.url != "http://x/fr-retail.epub" {
		t.Fatalf("want the preferred French release, got %+v", g)
	}

	// Nothing passes: the reason names the profile.
	_ = f.db.SetWishlistActiveJob(id, "")
	f.srch.results["Le Seigneur des Anneaux"] = []models.SearchResult{
		res("Le Seigneur des Anneaux [ENGLISH]", "s", "epub", 95, "http://x/en2.epub"),
	}
	before := f.dl.count()
	f.s.RunCtx(context.Background())
	if f.dl.count() != before {
		t.Fatalf("English release must not be grabbed: %+v", f.dl.last())
	}
	if got := f.item(id).LastResult; !strings.Contains(got, `"French" requires`) || !strings.Contains(got, "1 filtered") {
		t.Fatalf("reason: %q", got)
	}
}

func TestRun_WrongVolumeIsNeverGrabbed(t *testing.T) {
	f := newSchedFixture(t)
	id := f.want("Primal Hunter 5", "Zogarth", "ebook")
	var rs []models.SearchResult
	for _, v := range []string{"1", "2", "3", "4", "7"} {
		rs = append(rs, res("Zogarth - The Primal Hunter "+v+" (epub)", "p", "epub", 85, "http://x/ph"+v+".epub"))
	}
	f.srch.results["Primal Hunter 5"] = rs
	f.s.RunCtx(context.Background())
	if f.dl.count() != 0 {
		t.Fatalf("grabbed another volume: %+v", f.dl.last())
	}
	if got := f.item(id).LastResult; !strings.Contains(got, "wrong volume") {
		t.Fatalf("reason: %q", got)
	}
	_ = f.db.SetWishlistActiveJob(id, "")
	f.srch.results["Primal Hunter 5"] = append(rs, res("The Primal Hunter, Book 5", "p", "epub", 85, "http://x/ph5.epub"))
	f.s.RunCtx(context.Background())
	if g := f.dl.last(); g.url != "http://x/ph5.epub" {
		t.Fatalf("want volume 5, got %+v", g)
	}
}

func TestWrongVolume(t *testing.T) {
	cases := []struct {
		wanted, release string
		wrong           bool
	}{
		{"Primal Hunter 5", "The Primal Hunter 7", true},
		{"Primal Hunter 5", "Primal Hunter Vol. 5", false},
		{"Primal Hunter 5", "Primal Hunter 05 [EPUB]", false},
		{"Primal Hunter 5", "Primal Hunter", false},
		{"Dune, Book 2", "Dune Book 3", true},
		{"Dune, Book 2", "Dune Messiah", false},
		{"L'Assassin royal, Tome 2", "L'Assassin royal Tome 3", true},
		{"Fahrenheit 451", "Fahrenheit 451 (50th Anniversary)", false},
		{"1984", "1984 Orwell", false},
		{"Dune", "Dune 2", false},
		// Compact markers: "T21", "v05" compare like "Tome 21", "Vol 5".
		{"Dandadan T21", "Dandadan T22", true},
		{"Dandadan T21", "Dandadan Tome 21", false},
		{"Dandadan T21", "Dandadan.T21.Yukinobu.Tatsu.FR.[CBZ]-Dogbanov", false},
		{"Primal Hunter Tome 5", "Primal.Hunter.T06.Zogarth.2026.FRENCH.[M4B]-SGFX", true},
		{"One Piece v105", "One Piece v106", true},
	}
	for _, c := range cases {
		if got := wrongVolume(c.wanted, c.release); got != c.wrong {
			t.Errorf("wrongVolume(%q, %q) = %v, want %v", c.wanted, c.release, got, c.wrong)
		}
	}
}

// A Prowlarr release carries the protocol and an indexer download link: it must
// go to the torrent client with the media type's qBittorrent target, never to
// the direct downloader (whose outbound guard rejects the Prowlarr LAN origin).
func TestRun_TorrentReleaseGoesToTheTorrentClient(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.QBSavePath, f.cfg.QBCategory = "/downloads/books", "librarr"
	f.cfg.QBMangaSavePath, f.cfg.QBMangaCategory = "/downloads/manga", "manga"
	id := f.want("Dandadan T21", "", "manga")
	r := res("Dandadan.T21.FRENCH.CBZ", "torrent", "cbz", 95, "http://prowlarr:9696/1/download?apikey=k&link=abc")
	r.DownloadProtocol, r.InfoHash = "torrent", "c7bd657fcd4b49fa48ad1cfd079ea16b87a40566"
	f.srch.results["Dandadan T21"] = []models.SearchResult{r}

	stats := f.s.RunCtx(context.Background())
	if stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	g := f.dl.last()
	if g.kind != "torrent" || g.url != r.DownloadURL || g.hash != r.InfoHash {
		t.Fatalf("grabbed %+v, want the Prowlarr link through the torrent client", g)
	}
	if g.savePath != "/downloads/manga" || g.category != "manga" {
		t.Fatalf("qBittorrent target %q/%q, want the manga save path and category", g.savePath, g.category)
	}
	if it := f.item(id); it.ActiveJobID == "" {
		t.Fatalf("row after grab must track the in-flight torrent: %+v", it)
	}
}

// Nyaa-style feeds put the magnet in download_url with no protocol field.
func TestRun_MagnetInDownloadURLIsATorrent(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.QBSavePath, f.cfg.QBCategory = "/downloads/books", "librarr"
	f.want("Some Novel", "", "ebook")
	f.srch.results["Some Novel"] = []models.SearchResult{
		res("Some Novel [EPUB]", "nyaa_manga", "epub", 90, "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"),
	}

	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	g := f.dl.last()
	if g.kind != "torrent" || !strings.HasPrefix(g.url, "magnet:") || g.category != "librarr" {
		t.Fatalf("grabbed %+v, want a magnet handed to the torrent client with the ebook category", g)
	}
}

// Direct sources (Gutenberg, Z-Library, ...) keep using the direct downloader.
func TestRun_DirectReleaseStillUsesTheDirectDownloader(t *testing.T) {
	f := newSchedFixture(t)
	f.want("Dune", "", "ebook")
	f.srch.results["Dune"] = []models.SearchResult{res("Dune", "gutenberg", "epub", 90, "https://www.gutenberg.org/ebooks/1.epub")}

	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if g := f.dl.last(); g.kind != "direct" {
		t.Fatalf("grabbed %+v, want the direct downloader", g)
	}
}

// With LANGUAGE_PREFERRED=fr, a French release beats an English one of the
// same format and score; in "require" mode the English one is rejected with
// a language reason, and an untagged release is never rejected.
func TestRun_LanguagePreferenceDecidesBetweenEqualReleases(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.LanguagePreferred, f.cfg.LanguageMode, f.cfg.LanguageBonus = []string{"fr"}, "prefer", 30
	f.want("Primal Hunter 5", "Zogarth", "ebook")
	en := res("Primal Hunter 5 ENGLISH EPUB", "src", "epub", 90, "http://x/en.epub")
	en.Language = "en"
	fr := res("Primal.Hunter.Tome.5.FRENCH.[EPUB]", "src", "epub", 90, "http://x/fr.epub")
	fr.Language = "fr"
	f.srch.results["Primal Hunter 5"] = []models.SearchResult{en, fr}

	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if g := f.dl.last(); g.url != "http://x/fr.epub" {
		t.Fatalf("grabbed %+v, want the French release", g)
	}
}

func TestRun_LanguageRequireRejectsOtherTaggedLanguagesOnly(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.LanguagePreferred, f.cfg.LanguageMode, f.cfg.LanguageBonus = []string{"fr"}, "require", 30
	id := f.want("Primal Hunter 5", "Zogarth", "ebook")
	en := res("Primal Hunter 5 ENGLISH EPUB", "src", "epub", 90, "http://x/en.epub")
	en.Language = "en"
	f.srch.results["Primal Hunter 5"] = []models.SearchResult{en}

	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 0 {
		t.Fatalf("English-only release must be rejected: %+v", stats)
	}
	if it := f.item(id); !strings.Contains(it.LastResult, "language en") {
		t.Fatalf("last result should name the language rejection: %q", it.LastResult)
	}

	untagged := res("Primal Hunter 5 EPUB", "src", "epub", 90, "http://x/untagged.epub")
	f.srch.results["Primal Hunter 5"] = []models.SearchResult{untagged}
	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("an untagged release must still be grabbed in require mode: %+v", stats)
	}
}

// A release qBittorrent already holds (409) is blocklisted and the next
// acceptable one is grabbed; the next scan does not offer the first again.
func TestRun_ReleaseAlreadyInClientFallsBackToTheNextOne(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.QBSavePath, f.cfg.QBCategory = "/downloads/books", "librarr"
	f.want("Primal Hunter", "", "ebook")
	first := res("Primal.Hunter.Tome.1.FR.[EPUB]", "torrent", "epub", 95, "http://prowlarr:9696/1/download?link=t1")
	first.DownloadProtocol, first.InfoHash = "torrent", "1111111111111111111111111111111111111111"
	second := res("Primal.Hunter.Tome.2.FR.[EPUB]", "torrent", "epub", 85, "http://prowlarr:9696/1/download?link=t2")
	second.DownloadProtocol, second.InfoHash = "torrent", "2222222222222222222222222222222222222222"
	f.srch.results["Primal Hunter"] = []models.SearchResult{first, second}
	f.dl.present = map[string]bool{first.DownloadURL: true}

	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if g := f.dl.last(); g.url != second.DownloadURL {
		t.Fatalf("grabbed %+v, want the second release", g)
	}
	if !f.db.IsBlocklisted("", first.InfoHash) {
		t.Fatal("the release already in the client must be blocklisted")
	}
}

// When every acceptable release is already in the client the scan records a
// search outcome, not a grab error, and grabs nothing.
func TestRun_AllReleasesAlreadyInClient(t *testing.T) {
	f := newSchedFixture(t)
	f.want("Dandadan", "", "manga")
	r := res("Dandadan.T22.FR.[CBZ]", "torrent", "cbz", 90, "http://prowlarr:9696/1/download?link=t22")
	r.DownloadProtocol, r.InfoHash = "torrent", "3333333333333333333333333333333333333333"
	f.srch.results["Dandadan"] = []models.SearchResult{r}
	f.dl.present = map[string]bool{r.DownloadURL: true}

	stats := f.s.RunCtx(context.Background())
	if stats.Grabbed != 0 || len(f.dl.grabs) != 0 {
		t.Fatalf("stats %+v grabs %+v, want nothing grabbed", stats, f.dl.grabs)
	}
	stats = f.s.RunCtx(context.Background())
	if stats.Matched != 0 {
		t.Fatalf("second scan matched the blocklisted release again: %+v", stats)
	}
}

// A series-level wanted item skips volumes already in the library and grabs
// the lowest missing one, whatever the score order.
func TestRun_SeriesGrabsTheLowestMissingVolume(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.QBSavePath, f.cfg.QBCategory = "/downloads/manga", "manga"
	f.want("Dandadan", "", "manga")
	mk := func(title, link, hash string, score float64) models.SearchResult {
		r := res(title, "torrent", "cbz", score, "http://prowlarr:9696/1/download?link="+link)
		r.DownloadProtocol, r.InfoHash = "torrent", hash
		return r
	}
	f.srch.results["Dandadan"] = []models.SearchResult{
		mk("Dandadan.T16.FRENCH.CBZ", "t16", "1616161616161616161616161616161616161616", 99),
		mk("Dandadan.T25.FRENCH.CBZ", "t25", "2525252525252525252525252525252525252525", 95),
		mk("Dandadan.T24.FRENCH.CBZ", "t24", "2424242424242424242424242424242424242424", 80),
	}
	f.s.ownedVolumes = func(_ context.Context, title, mediaType string) (map[int]bool, bool) {
		owned := map[int]bool{}
		for i := 1; i <= 23; i++ {
			owned[i] = true
		}
		return owned, true
	}
	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if g := f.dl.last(); !strings.Contains(g.url, "link=t24") {
		t.Fatalf("grabbed %+v, want volume 24", g)
	}
}

// Every volume found is already shelved: nothing is grabbed.
func TestRun_SeriesWithEveryVolumeOwnedGrabsNothing(t *testing.T) {
	f := newSchedFixture(t)
	f.want("Dandadan", "", "manga")
	r := res("Dandadan.T16.FRENCH.CBZ", "torrent", "cbz", 99, "http://prowlarr:9696/1/download?link=t16")
	r.DownloadProtocol = "torrent"
	f.srch.results["Dandadan"] = []models.SearchResult{r}
	f.s.ownedVolumes = func(context.Context, string, string) (map[int]bool, bool) {
		return map[int]bool{16: true}, true
	}
	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 0 {
		t.Fatalf("stats: %+v, want nothing grabbed", stats)
	}
}

// A satisfied series item (a volume was imported) keeps following the series.
func TestRun_SatisfiedSeriesKeepsFollowing(t *testing.T) {
	f := newSchedFixture(t)
	f.cfg.AutoUpgradeEnabled = false
	id := f.want("Dandadan", "", "manga")
	f.addFile(id, "Dandadan - Vol. 01", "cbz")
	r := res("Dandadan.T24.FRENCH.CBZ", "torrent", "cbz", 90, "http://prowlarr:9696/1/download?link=t24")
	r.DownloadProtocol = "torrent"
	f.srch.results["Dandadan"] = []models.SearchResult{r}
	f.s.ownedVolumes = func(context.Context, string, string) (map[int]bool, bool) {
		return map[int]bool{1: true, 23: true}, true
	}
	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 1 {
		t.Fatalf("stats: %+v, want the next volume grabbed", stats)
	}
}

// A single novel wished for by title is not turned into a series hunt.
func TestRun_SingleBookIsNotFollowedAsASeries(t *testing.T) {
	f := newSchedFixture(t)
	f.want("Dune", "", "ebook")
	r := res("Dune 2 [EPUB]", "torrent", "epub", 90, "http://prowlarr:9696/1/download?link=d2")
	r.DownloadProtocol = "torrent"
	r2 := res("Dune [EPUB]", "torrent", "epub", 85, "http://prowlarr:9696/1/download?link=d1")
	r2.DownloadProtocol = "torrent"
	f.srch.results["Dune"] = []models.SearchResult{r, r2}
	f.s.ownedVolumes = func(context.Context, string, string) (map[int]bool, bool) {
		return map[int]bool{1: true}, true
	}
	f.s.RunCtx(context.Background())
	if g := f.dl.last(); !strings.Contains(g.url, "link=d2") {
		t.Fatalf("a one-volume book must rank as before (best score wins): %+v", g)
	}
}

// A followed series never grabs an unnumbered release (an omnibus or the
// first book under its bare title), even when no numbered volume is missing.
func TestRun_FollowedSeriesSkipsUnnumberedReleases(t *testing.T) {
	f := newSchedFixture(t)
	f.want("Primal Hunter", "", "ebook")
	r := res("The Primal Hunter: A LitRPG Adventure by Zogarth EPUB", "torrent", "epub", 90, "http://prowlarr:9696/1/download?link=en")
	r.DownloadProtocol = "torrent"
	f.srch.results["Primal Hunter"] = []models.SearchResult{r}
	f.s.ownedVolumes = func(context.Context, string, string) (map[int]bool, bool) {
		return map[int]bool{1: true, 2: true}, true
	}
	if stats := f.s.RunCtx(context.Background()); stats.Grabbed != 0 {
		t.Fatalf("stats: %+v, want nothing grabbed", stats)
	}
}
