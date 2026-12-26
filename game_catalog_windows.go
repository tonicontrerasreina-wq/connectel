//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type gameMetadata struct {
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Cover       string    `json:"cover"`
	Portrait    string    `json:"portrait,omitempty"`
	Screenshots []string  `json:"screenshots"`
	Trailer     string    `json:"trailer,omitempty"`
	Genres      []string  `json:"genres"`
	Developer   string    `json:"developer"`
	Release     string    `json:"release"`
	Source      string    `json:"source"`
	SourceURL   string    `json:"source_url"`
	Fetched     time.Time `json:"fetched"`
}

const fortniteHorizontalCover = "https://gmedia.playstation.com/is/image/SIEPDC/fortnite-keyart-01-en-30nov23?$facebook$"

var catalogHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) >= 4 {
		return fmt.Errorf("too many redirects")
	}
	host := req.URL.Hostname()
	if req.URL.Scheme != "https" || (!allowedArtwork(req.URL.String()) && host != "gamejolt.com" && host != "store.steampowered.com" && host != "www.google.com" && host != "store.epicgames.com" && host != "www.ea.com" && host != "www.ubisoft.com" && host != "kryo.to" && host != "www.kryo.to" && host != "fitgirl-repacks.site" && host != "www.fitgirl-repacks.site") {
		return fmt.Errorf("untrusted metadata redirect")
	}
	return nil
}}
var catalogState = struct {
	sync.Mutex
	data    map[string]gameMetadata
	pending map[string]bool
}{data: map[string]gameMetadata{}, pending: map[string]bool{}}
var catalogSlots = make(chan struct{}, 3)
var stripTags = regexp.MustCompile(`<[^>]*>`)
var repackSuffix = regexp.MustCompile(`(?i)\s*[\[\(](?:fitgirl|dodi|repack|multi\d|build\s|v\d)[^\]\)]*[\]\)]\s*$`)
var downloadSuffix = regexp.MustCompile(`(?i)\s+-\s+kryoto\s*$`)

func catalogKey(g gameFolder) string {
	// Bump after correcting source identity so bad cached images are fetched
	// again instead of surviving on disk for the normal metadata TTL.
	key := "v458|" + g.Source + "|" + g.SourceID + "|" + g.Name
	if g.Source == "minecraft" || g.Source == "microsoft" {
		key += "|official-v501-minecraft-art"
	}
	if usesFnafMovieGameJolt(g.Name) {
		key += "|gamejolt:896445"
	}
	return key
}
func metadataKey(g gameFolder) string {
	lang := "es"
	if metadataEnglish.Load() {
		lang = "en"
	}
	return catalogKey(g) + "|language=" + lang
}
func catalogPath(key, ext string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "TelegramFileDownloader", "artwork", fmt.Sprintf("%x.%s", sum, ext))
}
func cleanGameTitle(name string) string {
	name = html.UnescapeString(name)
	name = downloadSuffix.ReplaceAllString(name, "")
	for {
		next := repackSuffix.ReplaceAllString(name, "")
		if next == name {
			return strings.TrimSpace(name)
		}
		name = next
	}
}

// Keep the Telegram identifier intact for downloads and local-folder lookup;
// clean only the title presented to the user when a release tag is present.
func gameDisplayName(g gameFolder) string {
	if g.Source == "telegram" {
		if name := cleanGameTitle(g.Name); name != "" {
			return name
		}
	}
	return readableTitle(g)
}

// Some launchers only report an internal name such as "rocketleague".
var internalTitles = map[string]string{
	"rocketleague": "Rocket League", "fallguys": "Fall Guys", "deadbydaylight": "Dead by Daylight", "genshinimpact": "Genshin Impact",
	"thesims4": "The Sims 4", "satisfactory": "Satisfactory", "eldenring": "Elden Ring", "cyberpunk2077": "Cyberpunk 2077", "grandtheftautov": "Grand Theft Auto V",
}

func readableTitle(g gameFolder) string {
	name := g.Name
	if name == "" || name != strings.ToLower(name) || strings.ContainsAny(name, " -_") {
		return name
	}
	if title := internalTitles[name]; title != "" {
		return title
	}
	if m, ok := cachedGameMetadata(g); ok && m.Title != name && normalizedGameTitle(m.Title) == normalizedGameTitle(name) {
		return m.Title
	}
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}

var titleAccents = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n")

func normalizedGameTitle(name string) string {
	name = strings.ToLower(cleanGameTitle(name))
	name = strings.ReplaceAll(name, "&", "and")
	name = titleAccents.Replace(name)
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, name)
}

// A translated article is interchangeable only if both titles have one.
func articleTitleKey(name string) string {
	words := strings.Fields(strings.ToLower(cleanGameTitle(name)))
	if len(words) > 1 {
		switch words[0] {
		case "the", "los", "las", "el", "la", "le", "les":
			return normalizedGameTitle(strings.Join(words[1:], " "))
		}
	}
	return ""
}
func sameGameTitle(a, b string) bool {
	left, right := strings.Fields(strings.ToLower(cleanGameTitle(a))), strings.Fields(strings.ToLower(cleanGameTitle(b)))
	articles := map[string]bool{"the": true, "los": true, "las": true, "el": true, "la": true, "le": true, "les": true}
	if len(left) > 1 && len(right) > 1 && articles[left[0]] && articles[right[0]] {
		a, b = strings.Join(left[1:], " "), strings.Join(right[1:], " ")
	}
	a, b = normalizedGameTitle(a), normalizedGameTitle(b)
	return a != "" && a == b
}

// Store titles may include a publisher, a Roman numeral or a descriptive
// subtitle absent from a Telegram filename. Keep edition/sequel matching strict.
func storeTitleKey(s string) string {
	s = strings.ToLower(cleanGameTitle(s))
	s = strings.ReplaceAll(s, "’", "'")
	s = strings.NewReplacer("assassins's", "assassin's", "marvel's ", "", "®", "", "™", "").Replace(s)
	parts := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, p := range parts {
		switch p {
		case "iv":
			parts[i] = "4"
		case "iii":
			parts[i] = "3"
		case "ii":
			parts[i] = "2"
		case "vi":
			parts[i] = "6"
		case "v":
			parts[i] = "5"
		}
	}
	return normalizedGameTitle(strings.Join(parts, ""))
}
func sameStoreGameTitle(a, b string) bool {
	if sameGameTitle(a, b) || (storeTitleKey(a) != "" && storeTitleKey(a) == storeTitleKey(b)) {
		return true
	}
	if articleTitleKey(a) != "" && articleTitleKey(a) == articleTitleKey(b) {
		return true
	}
	aliases := map[string]string{
		"hitman3":                 "hitmanworldofassassination",
		"halfsworddemo":           "halfswordtechdemo",
		"basementtothesky demo":   "basementtothesky",
		"grandthefautovenchanced": "grandtheftautovenhanced",
		"eldengring":              "eldenring",
		"sporecollection":         "spore",
		"uebs2":                   "ultimateepicbattlesimulator2",
		"beamng":                  "beamngdrive",
	}
	left, right := normalizedGameTitle(a), normalizedGameTitle(b)
	for key, alias := range aliases {
		first, second := normalizedGameTitle(key), normalizedGameTitle(alias)
		if (left == first && right == second) || (left == second && right == first) {
			return true
		}
	}
	// Only accept a substantial descriptive subtitle separated by a dash.
	parts := strings.SplitN(b, " - ", 2)
	if len(parts) != 2 || storeTitleKey(a) != storeTitleKey(parts[0]) || len(strings.Fields(parts[1])) < 3 {
		return false
	}
	suffix := strings.ToLower(parts[1])
	for _, excluded := range []string{"demo", "remaster", "edition", "soundtrack", "bundle", "dlc"} {
		if strings.Contains(suffix, excluded) {
			return false
		}
	}
	return !strings.ContainsAny(suffix, "0123456789")
}
func storeSearchTerms(name string) []string {
	clean := cleanGameTitle(name)
	simple := strings.NewReplacer("’", "'", "assassins's", "assassin's", " - ", " ").Replace(strings.ToLower(clean))
	if simple == clean {
		return []string{clean}
	}
	return []string{clean, simple}
}

// Preserve independently obtained fields; a partial refresh must not erase
// a usable cover, description or gallery already cached.
func mergeGameMetadata(fresh, previous gameMetadata) gameMetadata {
	if fresh.Title == "" {
		fresh.Title = previous.Title
	}
	if fresh.Description == "" {
		fresh.Description = previous.Description
	}
	if fresh.Cover == "" {
		fresh.Cover = previous.Cover
	}
	if len(fresh.Screenshots) == 0 {
		fresh.Screenshots = previous.Screenshots
	}
	if fresh.Trailer == "" {
		fresh.Trailer = previous.Trailer
	}
	if len(fresh.Genres) == 0 {
		fresh.Genres = previous.Genres
	}
	if fresh.Developer == "" {
		fresh.Developer = previous.Developer
	}
	if fresh.Release == "" {
		fresh.Release = previous.Release
	}
	if fresh.Source == "" {
		fresh.Source = previous.Source
	}
	if fresh.SourceURL == "" {
		fresh.SourceURL = previous.SourceURL
	}
	return fresh
}
func catalogText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(stripTags.ReplaceAllString(s, " "))), " ")
}
func catalogRead(ctx context.Context, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "TelegramVault/4.41 (game metadata)")
	req.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.7")
	resp, err := catalogHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("metadata HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if len(b) > 4*1024*1024 {
		return nil, fmt.Errorf("metadata too large")
	}
	return b, err
}

func catalogReadRetry(ctx context.Context, target string) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		data, err := catalogRead(ctx, target)
		if err == nil {
			return data, nil
		}
		last = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, last
}
func steamMetadata(ctx context.Context, id string) (gameMetadata, error) {
	if _, err := strconv.ParseUint(id, 10, 32); err != nil {
		return gameMetadata{}, err
	}
	lang := "spanish"
	if metadataEnglish.Load() {
		lang = "english"
	}
	b, err := catalogRead(ctx, "https://store.steampowered.com/api/appdetails?appids="+id+"&l="+lang+"&cc=es")
	if err != nil {
		return gameMetadata{}, err
	}
	var result map[string]struct {
		Success bool
		Data    struct {
			Name             string
			Type             string
			ShortDescription string `json:"short_description"`
			HeaderImage      string `json:"header_image"`
			Screenshots      []struct {
				Path string `json:"path_full"`
			}
			Movies []struct {
				MP4 struct {
					Max   string `json:"max"`
					MP480 string `json:"480"`
				} `json:"mp4"`
			} `json:"movies"`
			Developers []string
			Genres     []struct{ Description string }
			Release    struct{ Date string } `json:"release_date"`
		}
	}
	if err = json.Unmarshal(b, &result); err != nil {
		return gameMetadata{}, err
	}
	entry := result[id]
	d := entry.Data
	if !entry.Success || (d.Type != "game" && d.Type != "demo") {
		return gameMetadata{}, fmt.Errorf("not a game")
	}
	m := gameMetadata{Title: d.Name, Description: catalogText(d.ShortDescription), Cover: d.HeaderImage, Developer: strings.Join(d.Developers, ", "), Release: d.Release.Date, Source: "Steam", SourceURL: "https://store.steampowered.com/app/" + id + "/", Fetched: time.Now()}
	for _, video := range d.Movies {
		target := video.MP4.Max
		if target == "" {
			target = video.MP4.MP480
		}
		if strings.HasPrefix(target, "https://") {
			m.Trailer = target
			break
		}
	}
	for _, s := range d.Screenshots {
		if len(m.Screenshots) >= 6 {
			break
		}
		m.Screenshots = append(m.Screenshots, s.Path)
	}
	for _, g := range d.Genres {
		m.Genres = append(m.Genres, g.Description)
	}
	return m, nil
}

var googleSteam = regexp.MustCompile(`https://store\.steampowered\.com/app/(\d+)`)
var googleOfficial = regexp.MustCompile(`https://(?:store\.epicgames\.com|www\.ea\.com|www\.ubisoft\.com|www\.gog\.com|gamejolt\.com|[a-z0-9-]+\.itch\.io)/[^\s"<>&]+`)
var googleImageURL = regexp.MustCompile(`https://encrypted-tbn[0-9]*\.gstatic\.com/images\?[^\s"<>\\]+`)
var googleWikiURL = regexp.MustCompile(`https://(?:es|en)\.wikipedia\.org/wiki/[^\s"<>?&\\]+`)

func googleWikiMetadata(ctx context.Context, page, name string) gameMetadata {
	for _, target := range googleWikiURL.FindAllString(page, 12) {
		u, err := url.Parse(target)
		if err != nil {
			continue
		}
		title := strings.ReplaceAll(strings.TrimPrefix(u.Path, "/wiki/"), "_", " ")
		base := strings.TrimSuffix(strings.TrimSuffix(title, " (video game)"), " (videojuego)")
		if !sameGameTitle(base, name) {
			continue
		}
		raw, err := catalogRead(ctx, "https://"+u.Host+"/api/rest_v1/page/summary/"+url.PathEscape(strings.ReplaceAll(title, " ", "_")))
		if err != nil {
			continue
		}
		var entry struct {
			Extract, Description, Type string
			Thumbnail                  struct {
				Source string `json:"source"`
			} `json:"thumbnail"`
		}
		if json.Unmarshal(raw, &entry) != nil || entry.Type == "disambiguation" || entry.Extract == "" {
			continue
		}
		kind := strings.ToLower(entry.Description + " " + entry.Extract)
		if !strings.Contains(kind, "videojuego") && !strings.Contains(kind, "video game") {
			continue
		}
		return gameMetadata{Title: name, Description: catalogText(entry.Extract), Cover: entry.Thumbnail.Source, Source: "Wikipedia", SourceURL: target, Fetched: time.Now()}
	}
	return gameMetadata{}
}

var metaTag = regexp.MustCompile(`(?is)<meta\s+[^>]+>`)
var metaAttr = regexp.MustCompile(`(?is)([\w:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
var imageTag = regexp.MustCompile(`(?is)<img\s+[^>]*>`)
var screenshotFilename = regexp.MustCompile(`(?i)(?:^|[/_.-])(?:ss|screenshot|screenshots|gameplay)(?:[/_.-]|$)`)

func htmlAttributes(tag string) map[string]string {
	fields := map[string]string{}
	for _, a := range metaAttr.FindAllStringSubmatch(tag, -1) {
		fields[strings.ToLower(a[1])] = html.UnescapeString(a[2] + a[3])
	}
	return fields
}

func metadataPageAttributes(page string) map[string]string {
	attrs := map[string]string{}
	for _, tag := range metaTag.FindAllString(page, -1) {
		fields := htmlAttributes(tag)
		key := fields["property"]
		if key == "" {
			key = fields["name"]
		}
		if key != "" {
			attrs[strings.ToLower(key)] = fields["content"]
		}
	}
	return attrs
}

func isGameplayImageURL(target string) bool {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil {
		return false
	}
	return screenshotFilename.MatchString(strings.ToLower(u.Path))
}

func isDirectImageURL(target string) bool {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil {
		return false
	}
	path := strings.ToLower(u.Path)
	return strings.HasSuffix(path, ".jpg") || strings.HasSuffix(path, ".jpeg") || strings.HasSuffix(path, ".png") || strings.HasSuffix(path, ".webp")
}

// Select the highest-resolution image advertised by the page. Wordpress and
// lazy-loading plugins often put a thumbnail in src and the full image in
// href, data-orig-file, or srcset.
func fitGirlImageURL(tag string) string {
	attrs := htmlAttributes(tag)
	for _, key := range []string{"href", "data-orig-file", "data-large-file", "data-full-url", "data-lazy-src", "data-src"} {
		candidate := strings.TrimSpace(attrs[key])
		if candidate != "" && isDirectImageURL(candidate) {
			return candidate
		}
	}
	if srcset := strings.TrimSpace(attrs["srcset"]); srcset != "" {
		parts := strings.Split(srcset, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.Fields(strings.TrimSpace(parts[i]))
			if len(candidate) > 0 && isDirectImageURL(candidate[0]) {
				return candidate[0]
			}
		}
	}
	return strings.TrimSpace(attrs["src"])
}

var fitGirlImageAnchor = regexp.MustCompile(`(?is)<a\b[^>]*>.*?</a>`)

func fitGirlScreenshotURLs(section, pageURL string) []string {
	var candidates []string
	add := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		base, err := url.Parse(pageURL)
		if err != nil {
			return
		}
		u, err := url.Parse(candidate)
		if err != nil {
			return
		}
		candidate = base.ResolveReference(u).String()
		if strings.HasPrefix(strings.ToLower(candidate), "http://") {
			candidate = "https://" + strings.TrimPrefix(candidate, "http://")
		}
		if allowedArtwork(candidate) && isDirectImageURL(candidate) && !strings.Contains(strings.ToLower(candidate), "torrent-stats") {
			candidates = append(candidates, candidate)
		}
	}
	for _, anchor := range fitGirlImageAnchor.FindAllString(section, 32) {
		attrs := htmlAttributes(anchor)
		if isDirectImageURL(attrs["href"]) {
			add(attrs["href"])
			continue
		}
		for _, tag := range imageTag.FindAllString(anchor, 4) {
			add(fitGirlImageURL(tag))
		}
	}
	// Some themes leave images unlinked; retain their best available lazy or
	// srcset URL rather than dropping the gameplay gallery.
	if len(candidates) == 0 {
		for _, tag := range imageTag.FindAllString(section, 18) {
			add(fitGirlImageURL(tag))
		}
	}
	return candidates
}

// Kryoto is queried only for catalog metadata. The details endpoint also
// contains release/download fields; the response type intentionally ignores
// them so no download URLs enter Connectel's game metadata.
func kryotoMetadata(ctx context.Context, name string) gameMetadata {
	type card struct {
		Slug            string `json:"slug"`
		Title           string `json:"title"`
		Cover           string `json:"cover"`
		CoverHorizontal string `json:"cover_horizontal"`
		Short           string `json:"short"`
	}
	for _, term := range storeSearchTerms(cleanGameTitle(name)) {
		b, err := catalogRead(ctx, "https://kryo.to/api/games/cards?q="+url.QueryEscape(term))
		if err != nil {
			continue
		}
		var result struct {
			Cards []card `json:"cards"`
		}
		if json.Unmarshal(b, &result) != nil {
			continue
		}
		for _, c := range result.Cards {
			if c.Slug == "" || !sameStoreGameTitle(name, c.Title) {
				continue
			}
			detail, err := catalogRead(ctx, "https://kryo.to/api/games/"+url.PathEscape(c.Slug))
			if err != nil {
				continue
			}
			var envelope struct {
				Game struct {
					Title           string          `json:"title"`
					Developer       string          `json:"developer"`
					Year            int             `json:"year"`
					Short           string          `json:"short"`
					Description     json.RawMessage `json:"description"`
					Cover           string          `json:"cover"`
					CoverHorizontal string          `json:"cover_horizontal"`
					Screenshots     []string        `json:"screenshots"`
					Genres          []string        `json:"genres"`
				} `json:"game"`
			}
			if json.Unmarshal(detail, &envelope) != nil || !sameStoreGameTitle(name, envelope.Game.Title) {
				continue
			}
			game := envelope.Game
			description := game.Short
			var paragraphs []string
			if json.Unmarshal(game.Description, &paragraphs) == nil && len(paragraphs) > 0 {
				description = strings.Join(paragraphs, " ")
			} else {
				var single string
				if json.Unmarshal(game.Description, &single) == nil && strings.TrimSpace(single) != "" {
					description = single
				}
			}
			cover := game.CoverHorizontal
			if cover == "" {
				cover = game.Cover
			}
			if cover == "" {
				cover = c.CoverHorizontal
			}
			if cover == "" {
				cover = c.Cover
			}
			if !allowedArtwork(cover) {
				cover = ""
			}
			shots := uniqueGameplayScreenshots(cover, game.Screenshots)
			if len(shots) == 0 {
				rawShots, e := catalogRead(ctx, "https://kryo.to/api/games/"+url.PathEscape(c.Slug)+"/screenshots")
				if e == nil {
					var gallery struct {
						Shots []string `json:"shots"`
					}
					if json.Unmarshal(rawShots, &gallery) == nil {
						shots = uniqueGameplayScreenshots(cover, gallery.Shots)
					}
				}
			}
			genres := game.Genres
			if description == "" || cover == "" {
				continue
			}
			release := ""
			if game.Year > 0 {
				release = strconv.Itoa(game.Year)
			}
			return gameMetadata{Title: game.Title, Description: catalogText(description), Cover: cover,
				Screenshots: shots, Genres: genres, Developer: game.Developer, Release: release,
				Source: "Kryoto", Fetched: time.Now()}
		}
	}
	return gameMetadata{}
}

// FitGirl is consulted only after Kryoto. Its article summaries contain
// mirror/download text, so this parser deliberately reads only OpenGraph art
// and images in the article's Screenshots section; it never extracts links.
var fitgirlArticle = regexp.MustCompile(`(?is)<article\b.*?</article>`)
var fitgirlHeading = regexp.MustCompile(`(?is)<h[12]\b[^>]*class\s*=\s*["'][^"']*entry-title[^"']*["'][^>]*>(.*?)</h[12]>`)
var fitgirlAnchor = regexp.MustCompile(`(?is)<a\b[^>]*>.*?</a>`)
var fitgirlScreenshotHeading = regexp.MustCompile(`(?is)<h[23]\b[^>]*>[^<]*screenshots?[^<]*</h[23]>`)
var nextSectionHeading = regexp.MustCompile(`(?is)<h[23]\b`)
var fitgirlVersionSuffix = regexp.MustCompile(`(?i)\s*[–—-]\s*v?\d+\.\d+(?:[.\w-]*)(?:\s.*)?$`)

func sameFitgirlTitle(a, b string) bool {
	trim := func(s string) string {
		s = fitgirlVersionSuffix.ReplaceAllString(s, "")
		s = strings.TrimRight(strings.TrimSpace(s), " –—-")
		return strings.TrimSpace(s)
	}
	return sameStoreGameTitle(a, trim(b))
}

func fitgirlMetadata(ctx context.Context, name string) gameMetadata {
	for _, term := range storeSearchTerms(cleanGameTitle(name)) {
		values := url.Values{"s": []string{term}}
		page, err := catalogRead(ctx, "https://fitgirl-repacks.site/?"+values.Encode())
		if err != nil {
			continue
		}
		for _, article := range fitgirlArticle.FindAllString(string(page), -1) {
			heading := fitgirlHeading.FindStringSubmatch(article)
			if len(heading) < 2 {
				continue
			}
			anchor := fitgirlAnchor.FindString(heading[1])
			fields := htmlAttributes(anchor)
			title := catalogText(heading[1])
			if !sameFitgirlTitle(name, title) {
				continue
			}
			postURL, err := url.Parse(fields["href"])
			if err != nil || postURL.Scheme != "https" || (postURL.Host != "fitgirl-repacks.site" && postURL.Host != "www.fitgirl-repacks.site") {
				continue
			}
			post, err := catalogRead(ctx, postURL.String())
			if err != nil {
				continue
			}
			attrs := metadataPageAttributes(string(post))
			cover := attrs["og:image"]
			if !allowedArtwork(cover) {
				cover = ""
			}
			var shots []string
			body := string(post)
			if marker := fitgirlScreenshotHeading.FindStringIndex(body); marker != nil {
				section := body[marker[1]:]
				if end := nextSectionHeading.FindStringIndex(section); end != nil {
					section = section[:end[0]]
				}
				shots = append(shots, fitGirlScreenshotURLs(section, postURL.String())...)
			}
			shots = uniqueGameplayScreenshots(cover, shots)
			if cover == "" && len(shots) == 0 {
				continue
			}
			return gameMetadata{Title: name, Cover: cover, Screenshots: shots, Source: "FitGirl metadata", Fetched: time.Now()}
		}
	}
	return gameMetadata{}
}

func preferTelegramMetadata(primary, fallback gameMetadata) gameMetadata {
	if primary.Title == "" {
		primary.Title = fallback.Title
	}
	if primary.Cover == "" {
		primary.Cover = fallback.Cover
	}
	if primary.Description == "" {
		primary.Description = fallback.Description
	}
	primary.Screenshots = uniqueGameplayScreenshots(primary.Cover, append(primary.Screenshots, fallback.Screenshots...))
	if primary.Trailer == "" {
		primary.Trailer = fallback.Trailer
	}
	if len(primary.Genres) == 0 {
		primary.Genres = fallback.Genres
	}
	if primary.Developer == "" {
		primary.Developer = fallback.Developer
	}
	if primary.Release == "" {
		primary.Release = fallback.Release
	}
	if primary.Source == "" {
		primary.Source = fallback.Source
	}
	if primary.Source == "Kryoto" || primary.Source == "FitGirl metadata" {
		// Metadata providers are kept out of the game's source-link UI. In
		// particular, no repack article or its download links are exposed.
		primary.SourceURL = ""
	} else if primary.SourceURL == "" {
		primary.SourceURL = fallback.SourceURL
	}
	if primary.Fetched.IsZero() {
		primary.Fetched = fallback.Fetched
	}
	return primary
}

func officialMetadata(ctx context.Context, target, name string) (gameMetadata, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" {
		return gameMetadata{}, fmt.Errorf("invalid source")
	}
	if u.Host != "store.epicgames.com" && u.Host != "www.ea.com" && u.Host != "www.ubisoft.com" && u.Host != "www.gog.com" && u.Host != "gamejolt.com" && !strings.HasSuffix(u.Host, ".itch.io") {
		return gameMetadata{}, fmt.Errorf("unsupported source")
	}
	b, err := catalogRead(ctx, target)
	if err != nil {
		return gameMetadata{}, err
	}
	attrs := map[string]string{}
	for _, tag := range metaTag.FindAllString(string(b), -1) {
		fields := map[string]string{}
		for _, a := range metaAttr.FindAllStringSubmatch(tag, -1) {
			fields[strings.ToLower(a[1])] = html.UnescapeString(a[2] + a[3])
		}
		key := fields["property"]
		if key == "" {
			key = fields["name"]
		}
		if key != "" {
			attrs[key] = fields["content"]
		}
	}
	title := attrs["og:title"]
	for _, suffix := range []string{" | Download and Buy Today - Epic Games Store", " | Epic Games Store", " - Epic Games Store", " | Ubisoft (US)", " | Ubisoft (ES)", " - Official EA Site", " - Sitio oficial de EA", " on itch.io", " - itch.io", " on GOG.com", " - GOG.com", " - Game Jolt"} {
		title = strings.TrimSuffix(title, suffix)
	}
	if !sameGameTitle(title, name) {
		return gameMetadata{}, fmt.Errorf("ambiguous title")
	}
	description := attrs["og:description"]
	if description == "" {
		description = attrs["description"]
	}
	if description == "" {
		return gameMetadata{}, fmt.Errorf("no description")
	}
	cover := strings.TrimSpace(attrs["og:image"])
	if !allowedArtwork(cover) {
		return gameMetadata{}, fmt.Errorf("no usable cover")
	}
	return gameMetadata{Title: title, Description: catalogText(description), Cover: cover, Source: u.Host, SourceURL: target, Fetched: time.Now()}, nil
}

func nintendoOcarinaMetadata(ctx context.Context, game gameFolder) gameMetadata {
	if !strings.Contains(normalizedGameTitle(game.Name), "ocarinaoftime") || !strings.Contains(normalizedGameTitle(game.Name), "zelda") {
		return gameMetadata{}
	}
	// This is the 2026 Switch 2 remake page, not the older N64 page whose
	// hero art could make a gameplay/Epona image look like the game's cover.
	const page = "https://www.nintendo.com/en-gb/Games/Nintendo-Switch-2-games/The-Legend-of-Zelda-Ocarina-of-Time-3115664.html"
	b, err := catalogReadRetry(ctx, page)
	if err != nil {
		return gameMetadata{}
	}
	attrs := metadataPageAttributes(string(b))
	cover := strings.TrimSpace(attrs["og:image"])
	description := attrs["og:description"]
	var shots []string
	const screenshotPrefix = "https://www.nintendo.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/"
	for _, match := range regexp.MustCompile(`(?i)https://www\.nintendo\.com/eu/media/images/assets/nintendo_switch_2_games/thelegendofzeldaocarinaoftime/OcarinaOfTime_screenshot_[^"'<>\s]+\.(?:jpg|jpeg|png|webp)`).FindAllString(string(b), 16) {
		shot := html.UnescapeString(match)
		if strings.HasPrefix(shot, screenshotPrefix) && allowedArtwork(shot) {
			shots = append(shots, shot)
		}
	}
	shots = uniqueGameplayScreenshots(cover, shots)
	if !allowedArtwork(cover) || description == "" || len(shots) == 0 {
		return gameMetadata{}
	}
	return gameMetadata{Title: game.Name, Description: catalogText(description), Cover: cover,
		Screenshots: shots, Developer: "Nintendo", Release: "2026", Source: "Nintendo Switch 2", SourceURL: page, Fetched: time.Now()}
}

func fetchGameMetadata(ctx context.Context, g gameFolder) gameMetadata {
	var partial gameMetadata
	if m := nintendoOcarinaMetadata(ctx, g); m.Cover != "" {
		return m
	}
	if g.Source == "minecraft" && (g.SourceID == "java" || g.SourceID == "bedrock") {
		return minecraftCatalog(g)
	}
	if g.Source == "microsoft" && strings.HasPrefix(strings.ToLower(g.SourceID), "robloxcorporation.robloxgdk_") {
		if m := robloxCatalog(ctx); m.Description != "" && m.Cover != "" && len(m.Screenshots) > 0 {
			return m
		}
	}
	var telegramPreferred gameMetadata
	if g.Source == "telegram" {
		// Preserve saved metadata as the first choice (handled by the cache).
		// Prefer Kryoto's catalog entry. Use FitGirl only for missing artwork;
		// neither provider's download links enter the game metadata.
		kryotoCtx, cancelKryoto := context.WithTimeout(ctx, 8*time.Second)
		telegramPreferred = kryotoMetadata(kryotoCtx, cleanGameTitle(g.Name))
		cancelKryoto()
		if telegramPreferred.Cover != "" && telegramPreferred.Description != "" && len(telegramPreferred.Screenshots) >= 2 {
			telegramPreferred.Title = g.Name
			return telegramPreferred
		}
		fitgirlCtx, cancelFitgirl := context.WithTimeout(ctx, 7*time.Second)
		telegramPreferred = preferTelegramMetadata(telegramPreferred, fitgirlMetadata(fitgirlCtx, cleanGameTitle(g.Name)))
		cancelFitgirl()
		if telegramPreferred.Cover != "" && telegramPreferred.Description != "" {
			telegramPreferred.Title = g.Name
			return telegramPreferred
		}
		partial = telegramPreferred
	}
	known := map[string]string{"rocketleague": "252950", "fallguys": "1097150", "retrorewindvideostoresimulator": "3552140", "uebs2": "1468720", "lossims4": "1222670", "basementtotheskydemo": "4385770", "beamng": "284160", "hitman3": "1659040", "assassinsscreed4blackflag": "242050",
		"grandthefautovenchanced": "3240220", "eldengring": "1245620", "sporecollection": "17390"}
	if id := known[normalizedGameTitle(g.Name)]; id != "" {
		if m, err := steamMetadata(ctx, id); err == nil {
			if normalizedGameTitle(g.Name) == "basementtotheskydemo" && sameStoreGameTitle(g.Name, m.Title) {
				// Steam's demo listing has no short description and only one capture.
				// Keep its exact demo cover, but enrich it from the same game's main
				// listing, which publishes the description and gameplay gallery.
				if full, e := steamMetadata(ctx, "4258880"); e == nil && sameStoreGameTitle("Basement To The Sky", full.Title) {
					if m.Description == "" {
						m.Description = full.Description
					}
					m.Screenshots = uniqueGameplayScreenshots(m.Cover, append(m.Screenshots, full.Screenshots...))
					m.Title = g.Name
					m = preferTelegramMetadata(telegramPreferred, m)
					if m.Cover != "" && m.Description != "" && len(m.Screenshots) >= 2 {
						return m
					}
				}
			}
			if sameStoreGameTitle(g.Name, m.Title) && m.Cover != "" && m.Description != "" {
				return preferTelegramMetadata(telegramPreferred, m)
			}
			if sameStoreGameTitle(g.Name, m.Title) {
				partial = mergeGameMetadata(m, partial)
			}
		}
	}
	if normalizedGameTitle(g.Name) == "mousepiforhire" {
		if m, err := steamMetadata(ctx, "2416450"); err == nil && sameGameTitle(m.Title, g.Name) {
			if m.Cover != "" && m.Description != "" {
				return preferTelegramMetadata(telegramPreferred, m)
			}
			partial = mergeGameMetadata(m, partial)
		}
	}
	if usesFnafMovieGameJolt(g.Name) {
		if m, err := gameJoltMetadata(ctx); err == nil {
			if m.Cover != "" && m.Description != "" {
				return preferTelegramMetadata(telegramPreferred, m)
			}
			partial = mergeGameMetadata(m, partial)
		}
		// Continue through the normal sources if Game Jolt is temporarily unavailable.
	}
	if m, ok := providerGameMetadata(g); ok && len(m.Screenshots) >= 2 {
		return preferTelegramMetadata(telegramPreferred, m)
	}
	if g.Source == "steam" {
		if m, err := steamMetadata(ctx, g.SourceID); err == nil {
			if sameStoreGameTitle(g.Name, m.Title) && m.Cover != "" && m.Description != "" {
				return m
			}
			if sameStoreGameTitle(g.Name, m.Title) {
				partial = mergeGameMetadata(m, partial)
			}
		}
	}
	name := cleanGameTitle(g.Name)
	for _, term := range storeSearchTerms(name) {
		b, err := catalogRead(ctx, "https://store.steampowered.com/api/storesearch/?term="+url.QueryEscape(term)+"&l=spanish&cc=es")
		if err != nil {
			continue
		}
		var result struct {
			Items []struct {
				ID   int
				Name string
			}
		}
		if json.Unmarshal(b, &result) == nil {
			for _, item := range result.Items {
				if sameStoreGameTitle(name, item.Name) {
					if m, err := steamMetadata(ctx, strconv.Itoa(item.ID)); err == nil && sameStoreGameTitle(name, m.Title) {
						if m.Cover != "" && m.Description != "" {
							return preferTelegramMetadata(telegramPreferred, m)
						}
						partial = mergeGameMetadata(m, partial)
					}
				}
			}
		}
	}
	if m, err := steamIndexedMetadata(ctx, name); err == nil {
		if m.Cover != "" && m.Description != "" {
			return preferTelegramMetadata(telegramPreferred, m)
		}
		partial = mergeGameMetadata(m, partial)
	}
	if m := wikipediaTitleMetadata(ctx, name); m.Description != "" || m.Cover != "" {
		if m.Description != "" && m.Cover != "" {
			return preferTelegramMetadata(telegramPreferred, mergeGameMetadata(m, partial))
		}
		partial = mergeGameMetadata(m, partial)
	}
	// Google is a fallback discovery source. Never bypass consent, login or CAPTCHA.
	query := `"` + name + `" videojuego descripción screenshots`
	var fallback gameMetadata
	b, err := catalogRead(ctx, "https://www.google.com/search?q="+url.QueryEscape(query)+"&num=5")
	if err == nil {
		page := html.UnescapeString(string(b))
		if decoded, e := url.QueryUnescape(page); e == nil {
			page = decoded
		}
		seen := map[string]bool{}
		attempts := 0
		for _, hit := range googleSteam.FindAllStringSubmatch(page, -1) {
			if seen[hit[1]] {
				continue
			}
			seen[hit[1]] = true
			attempts++
			if attempts > 3 {
				break
			}
			if m, e := steamMetadata(ctx, hit[1]); e == nil && sameGameTitle(name, m.Title) {
				if m.Cover != "" && m.Description != "" {
					return preferTelegramMetadata(telegramPreferred, m)
				}
				partial = mergeGameMetadata(m, partial)
			}
		}
		for _, target := range googleOfficial.FindAllString(page, -1) {
			if seen[target] {
				continue
			}
			seen[target] = true
			attempts++
			if attempts > 5 {
				break
			}
			if m, e := officialMetadata(ctx, target, name); e == nil {
				fallback = m
				break
			}
		}
		if fallback.Description == "" {
			fallback = googleWikiMetadata(ctx, page, name)
		}
	}
	if m, ok := providerGameMetadata(g); ok && fallback.Description == "" {
		fallback = m
	}
	fallback = mergeGameMetadata(fallback, partial)
	if fallback.Description != "" || fallback.Cover != "" {
		return preferTelegramMetadata(telegramPreferred, fallback)
	}
	if m, ok := providerGameMetadata(g); ok {
		return preferTelegramMetadata(telegramPreferred, m)
	}
	return preferTelegramMetadata(telegramPreferred, gameMetadata{Title: g.Name, Fetched: time.Now()})
}
func cachedGameMetadata(g gameFolder) (gameMetadata, bool) {
	if official, ok := officialMinecraftMetadata(g); ok {
		return official, true
	}
	key := metadataKey(g)
	catalogState.Lock()
	m, ok := catalogState.data[key]
	catalogState.Unlock()
	if !ok || m.SourceURL == "" {
		if native, found := providerGameMetadata(g); found {
			return native, true
		}
	}
	return m, ok
}

func metadataCacheTTL(m gameMetadata) time.Duration {
	if m.Source == "Kryoto" || m.Source == "FitGirl metadata" {
		// These records intentionally omit source links from the UI; a missing
		// SourceURL must not make their metadata expire after only two hours.
		return 30 * 24 * time.Hour
	}
	return 7 * 24 * time.Hour
}

func metadataNeedsRefresh(m gameMetadata, cached bool, now time.Time) bool {
	if !cached {
		return true
	}
	age := now.Sub(m.Fetched)
	complete := m.Cover != "" && m.Description != "" && len(m.Screenshots) >= 2
	if m.Cover == "" && age >= 15*time.Minute {
		return true
	}
	if !complete && age >= 24*time.Hour {
		return true
	}
	return age >= metadataCacheTTL(m)
}

// Search-engine thumbnails do not prove the picture depicts this game.
func removeUnverifiedImages(m gameMetadata) (gameMetadata, bool) {
	bad := func(target string) bool {
		u, err := url.Parse(target)
		return err == nil && strings.HasSuffix(strings.ToLower(u.Hostname()), ".gstatic.com")
	}
	changed := false
	if bad(m.Cover) || (m.Source == "Google Images" && m.Cover != "") {
		m.Cover = ""
		changed = true
	}
	shots := make([]string, 0, len(m.Screenshots))
	seen := make(map[string]bool, len(m.Screenshots))
	for _, image := range m.Screenshots {
		if bad(image) || m.Source == "Google Images" {
			changed = true
		} else if image == "" || image == m.Cover || seen[image] {
			// A cover copied into the screenshots field is not a gameplay image.
			changed = true
		} else {
			seen[image] = true
			shots = append(shots, image)
		}
	}
	if changed {
		m.Screenshots = shots
		m.Fetched = time.Time{}
	}
	return m, changed
}
func requestGameMetadata(g gameFolder) bool {
	if _, ok := officialMinecraftMetadata(g); ok {
		return true
	}
	key := metadataKey(g)
	catalogState.Lock()
	if cached, ok := catalogState.data[key]; ok && (!metadataNeedsRefresh(cached, true, time.Now()) || time.Since(cached.Fetched) < 10*time.Minute) || catalogState.pending[key] {
		catalogState.Unlock()
		return true
	}
	// Avoid starting an unbounded number of workers when scrolling through a library.
	select {
	case catalogSlots <- struct{}{}:
	default:
		catalogState.Unlock()
		return false
	}
	catalogState.pending[key] = true
	catalogState.Unlock()
	go func() {
		defer func() {
			<-catalogSlots
			catalogState.Lock()
			delete(catalogState.pending, key)
			catalogState.Unlock()
			pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
		}()
		var m gameMetadata
		raw, e := os.ReadFile(catalogPath(key, "json"))
		cached := e == nil && json.Unmarshal(raw, &m) == nil
		m, _ = removeUnverifiedImages(m)
		// Keep the previous image visible while metadata refreshes, except for
		// titles whose previous cache was confirmed to point at the wrong edition.
		if (!cached || m.Cover == "") && !requiresFreshGameArtwork(g) {
			legacyKeys := make([]string, 0, 14)
			for _, version := range []string{"v459|", "v457|", "v456|", "v455|", "v454|", "v441|"} {
				legacyKeys = append(legacyKeys,
					strings.Replace(metadataKey(g), "v458|", version, 1),
					strings.Replace(catalogKey(g), "v458|", version, 1))
			}
			for _, legacyKey := range legacyKeys {
				var legacy gameMetadata
				old, err := os.ReadFile(catalogPath(legacyKey, "json"))
				if err != nil || json.Unmarshal(old, &legacy) != nil {
					continue
				}
				legacy, _ = removeUnverifiedImages(legacy)
				if legacy.Cover == "" || legacy.Title == "" || !sameStoreGameTitle(g.Name, legacy.Title) {
					continue
				}
				m.Title = g.Name
				m.Cover = legacy.Cover
				m.Screenshots = legacy.Screenshots
				m.Description = "" // language-specific metadata is fetched below
				m.SourceURL = ""
				m.Fetched = time.Time{}
				catalogState.Lock()
				catalogState.data[key] = m
				catalogState.Unlock()
				pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
				break
			}
		}
		if metadataNeedsRefresh(m, cached, time.Now()) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			fresh := fetchGameMetadata(ctx, g)
			cancel()
			fresh.Screenshots = uniqueGameplayScreenshots(fresh.Cover, append(fresh.Screenshots, knownGameplayScreenshots(g.Name)...))
			m = mergeGameMetadata(fresh, m)
			m, _ = removeUnverifiedImages(m)
			m.Fetched = time.Now()
			if encoded, e := json.Marshal(m); e == nil {
				writeArtworkCache(catalogPath(key, "json"), encoded)
			}
		}
		catalogState.Lock()
		catalogState.data[key] = m
		catalogState.Unlock()
	}()
	return true
}

func providerGameMetadata(g gameFolder) (gameMetadata, bool) {
	if g.Source != "epic" || g.Metadata == nil || !sameGameTitle(g.Name, g.Metadata.Title) || g.Metadata.Description == "" || g.Metadata.Cover == "" {
		return gameMetadata{}, false
	}
	m := *g.Metadata
	m.Description = catalogText(m.Description)
	m.Screenshots = uniqueGameplayScreenshots(m.Cover, append(m.Screenshots, knownGameplayScreenshots(g.Name)...))
	m.Fetched = time.Now()
	return m, true
}

// These catalogued URLs are actual gameplay captures, not the game's key art.
// Keep them separate from Cover so the detail gallery never counts a duplicate
// cover as a gameplay screenshot.
func knownGameplayScreenshots(name string) []string {
	switch normalizedGameTitle(name) {
	case "fortnite":
		return []string{
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105bo.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtmq.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtms.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105bt.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105br.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtmw.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105bs.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105bq.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtmt.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtmv.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sc105bu.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/scvtmr.jpg",
		}
	case "thelegendofzeldaocarinaoftime":
		return []string{
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeag.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeah.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeap.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeai.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeaj.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeaf.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeak.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeal.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeam.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeaq.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckeae.jpg",
			"https://images.igdb.com/igdb/image/upload/t_screenshot_huge/sckear.jpg",
		}
	case "basementtotheskydemo":
		// The demo's own store listing has only one capture. These are additional
		// official Steam gameplay captures from the same title's main store page.
		return []string{
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/193f5412efc4e320d36924239712134fb2445d07/ss_193f5412efc4e320d36924239712134fb2445d07.1920x1080.jpg?t=1794926007",
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/9633cd612fd926dceda5fd6bb9a26991363c373f/ss_9633cd612fd926dceda5fd6bb9a26991363c373f.1920x1080.jpg?t=1794926007",
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/611e1967c5d463b0310e2499a6197c952e3462ed/ss_611e1967c5d463b0310e2499a6197c952e3462ed.1920x1080.jpg?t=1794926007",
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/8df753e639e1c2c686e10876c54c79dc4c3aa4bb/ss_8df753e639e1c2c686e10876c54c79dc4c3aa4bb.1920x1080.jpg?t=1794926007",
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/eebfbfc492ed338d9ef24d68dab679e74db6ff05/ss_eebfbfc492ed338d9ef24d68dab679e74db6ff05.1920x1080.jpg?t=1794926007",
			"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/4258880/42657d0a7b8d7a9b4980a8bef4d6609ca72285bd/ss_42657d0a7b8d7a9b4980a8bef4d6609ca72285bd.1920x1080.jpg?t=1794926007",
		}
	}
	return nil
}

func uniqueGameplayScreenshots(cover string, shots []string) []string {
	seen := make(map[string]bool, len(shots))
	unique := make([]string, 0, len(shots))
	for _, shot := range shots {
		shot = strings.TrimSpace(shot)
		if shot == "" || shot == cover || seen[shot] {
			continue
		}
		seen[shot] = true
		unique = append(unique, shot)
		if len(unique) >= 12 {
			break
		}
	}
	return unique
}

func requiresFreshGameArtwork(g gameFolder) bool {
	if g.Source == "minecraft" && (g.SourceID == "java" || g.SourceID == "bedrock") {
		return true
	}
	switch normalizedGameTitle(g.Name) {
	case "thelegendofzeldaocarinaoftime", "basementtotheskydemo":
		return true
	default:
		return false
	}
}
func writeArtworkCache(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, e := os.CreateTemp(filepath.Dir(path), "artwork-*.tmp")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}
