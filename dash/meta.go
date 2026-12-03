package dash

// Title, channel and thumbnail of the YouTube video now playing, for the Now playing card. One
// oEmbed request per video (www.youtube.com/oembed: title, author_name, thumbnail_url) and one
// thumbnail fetch (i.ytimg.com), both by the app and cached in memory; the page gets the
// thumbnail from /api/thumb, so the window itself contacts nothing outside.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type videoMeta struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Channel string `json:"channel"`
	Thumb   bool   `json:"thumb"` // /api/thumb?id=… has an image
	thumb   []byte
	failed  time.Time
}

var (
	metaMu    sync.Mutex
	metaCache = map[string]*videoMeta{} // by video id; small (one entry per video played)
	metaBusy  = map[string]bool{}
	ytIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	ytLinkRe  = regexp.MustCompile(`(?:[?&]v=|youtu\.be/|/shorts/|/embed/|/live/)([A-Za-z0-9_-]{11})`)
)

// youtubeID of a page link, "" for other links.
func youtubeID(link string) string {
	if !strings.Contains(link, "youtu") {
		return ""
	}
	if m := ytLinkRe.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return ""
}

// metaFor returns what is known about a video and starts fetching it when nothing is (the page
// polls every few seconds, so it shows up on a later poll). nil while unknown.
func metaFor(id string) *videoMeta {
	if !ytIDRe.MatchString(id) {
		return nil
	}
	metaMu.Lock()
	defer metaMu.Unlock()
	m := metaCache[id]
	if (m == nil || (m.Title == "" && time.Since(m.failed) > 10*time.Minute)) && !metaBusy[id] {
		metaBusy[id] = true
		go fetchMeta(id)
	}
	if m == nil || m.Title == "" {
		return nil
	}
	return m
}

func fetchMeta(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	m := &videoMeta{ID: id}
	var o struct {
		Title  string `json:"title"`
		Author string `json:"author_name"`
		Thumb  string `json:"thumbnail_url"`
	}
	if b, err := metaGet(ctx, "https://www.youtube.com/oembed?format=json&url="+
		url.QueryEscape("https://www.youtube.com/watch?v="+id), 64<<10); err == nil && json.Unmarshal(b, &o) == nil {
		m.Title, m.Channel = o.Title, o.Author
		if strings.HasPrefix(o.Thumb, "https://i.ytimg.com/") {
			if img, err := metaGet(ctx, o.Thumb, 2<<20); err == nil {
				m.thumb, m.Thumb = img, true
			}
		}
	}
	if m.Title == "" {
		m.failed = time.Now() // private, removed or age-restricted: try again in 10 min
	}
	metaMu.Lock()
	metaCache[id] = m
	delete(metaBusy, id)
	if len(metaCache) > 50 { // drop the rest; it refills from what plays
		for k := range metaCache {
			if k != id {
				delete(metaCache, k)
			}
		}
	}
	metaMu.Unlock()
}

func metaGet(ctx context.Context, u string, max int64) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &url.Error{Op: "GET", URL: u, Err: http.ErrNotSupported}
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

func handleThumb(w http.ResponseWriter, r *http.Request) {
	metaMu.Lock()
	m := metaCache[r.URL.Query().Get("id")]
	metaMu.Unlock()
	if m == nil || len(m.thumb) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(m.thumb))
	w.Header().Set("Cache-Control", "max-age=3600")
	w.Write(m.thumb)
}
