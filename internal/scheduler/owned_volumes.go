package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JeremiahM37/librarr/internal/config"
)

// ownedVolumesFunc returns the volume numbers already on the shelf for a
// series-level wanted item. found is false when the library does not know the
// series (or cannot be asked): the scheduler then behaves as before.
type ownedVolumesFunc func(ctx context.Context, title, mediaType string) (owned map[int]bool, found bool)

// kavitaVolumes asks Kavita which volumes of a series exist, so a wanted
// series ("Dandadan") grabs the next missing volume instead of any volume.
type kavitaVolumes struct {
	cfg    *config.Config
	client *http.Client

	mu      sync.Mutex
	token   string
	tokenAt time.Time
}

func newKavitaVolumes(cfg *config.Config) *kavitaVolumes {
	return &kavitaVolumes{cfg: cfg, client: &http.Client{Timeout: 15 * time.Second}}
}

func (k *kavitaVolumes) enabled() bool {
	return k != nil && k.cfg != nil && k.cfg.KavitaURL != "" && k.cfg.KavitaUser != "" && k.cfg.KavitaPass != ""
}

func (k *kavitaVolumes) login(ctx context.Context) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.token != "" && time.Since(k.tokenAt) < 30*time.Minute {
		return k.token, nil
	}
	body, _ := json.Marshal(map[string]string{"username": k.cfg.KavitaUser, "password": k.cfg.KavitaPass})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(k.cfg.KavitaURL, "/")+"/api/Account/login", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("kavita login HTTP %d", resp.StatusCode)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.Token == "" {
		return "", fmt.Errorf("kavita login: no token")
	}
	k.token, k.tokenAt = out.Token, time.Now()
	return k.token, nil
}

func (k *kavitaVolumes) get(ctx context.Context, token, path string, into interface{}) error {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(k.cfg.KavitaURL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("kavita %s HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

func (k *kavitaVolumes) libraryFor(mediaType string) int {
	id := k.cfg.KavitaEbookLibraryID
	if mediaType == "manga" {
		id = k.cfg.KavitaMangaLibraryID
	}
	n, _ := strconv.Atoi(strings.TrimSpace(id))
	return n
}

// seriesKey compares series names the way a person would: case, accents of
// punctuation and spacing do not matter.
func seriesKey(s string) string {
	return strings.Join(volumeTokens(s), " ")
}

func (k *kavitaVolumes) Owned(ctx context.Context, title, mediaType string) (map[int]bool, bool) {
	if !k.enabled() || mediaType == "audiobook" {
		return nil, false
	}
	token, err := k.login(ctx)
	if err != nil {
		return nil, false
	}
	var found struct {
		Series []struct {
			SeriesID  int    `json:"seriesId"`
			Name      string `json:"name"`
			LibraryID int    `json:"libraryId"`
		} `json:"series"`
	}
	if err := k.get(ctx, token, "/api/Search/search?queryString="+url.QueryEscape(title), &found); err != nil {
		return nil, false
	}
	// The same series can exist twice in a library (two folders): every
	// matching one counts.
	want, lib := seriesKey(title), k.libraryFor(mediaType)
	owned := map[int]bool{}
	matched := false
	for _, s := range found.Series {
		if seriesKey(s.Name) != want || (lib != 0 && s.LibraryID != lib) {
			continue
		}
		var vols []struct {
			MinNumber float64 `json:"minNumber"`
			MaxNumber float64 `json:"maxNumber"`
		}
		if err := k.get(ctx, token, fmt.Sprintf("/api/Series/volumes?seriesId=%d", s.SeriesID), &vols); err != nil {
			return nil, false
		}
		matched = true
		for _, v := range vols {
			// Loose chapters and specials carry 0 or a large negative sentinel.
			if v.MinNumber < 1 || v.MaxNumber > 10000 {
				continue
			}
			for n := int(math.Floor(v.MinNumber)); n <= int(math.Floor(v.MaxNumber)); n++ {
				owned[n] = true
			}
		}
	}
	return owned, matched && len(owned) > 0
}
