package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/torwin-job/musik-plugin-yandex/internal/yandex"
)

const (
	pluginID     = "yandex"
	protocolV1   = "1"
	maxRequest   = 1 << 20
	maxItems     = 100
	defaultLimit = 8
	// publicDesktopSignKey is the Yandex Music Windows desktop client key.
	// It ships inside the official client and is not an account secret.
	publicDesktopSignKey = "kzqU4XhfCaY6B6JTHODeq5"
)

type request struct {
	Type     string `json:"type"`
	Protocol string `json:"protocol"`
	ID       string `json:"id"`
	Action   string `json:"action"`
	Input    struct {
		Query   string `json:"query"`
		Limit   int    `json:"limit"`
		URL     string `json:"url"`
		Library string `json:"library"`
		DestDir string `json:"dest_dir"`
	} `json:"input"`
}

type failure struct {
	code    string
	message string
}

func (e failure) Error() string { return e.message }

type mediaItem struct {
	track yandex.Track
	place yandex.Placement
}

func main() {
	code := run(os.Args[1:])
	os.Exit(code)
}

func run(args []string) int {
	if len(args) < 1 {
		return 2
	}
	switch args[0] {
	case "describe":
		return emit(map[string]any{
			"type": "describe", "protocol": protocolV1, "id": pluginID,
			"name": "Яндекс Музыка", "version": "1.1.0",
			"description":  "Поиск и импорт из Яндекс Музыки. Нужен вход администратора.",
			"capabilities": []string{"library.search", "library.import_url"},
		})
	case "run":
		return runRequest()
	case "auth-start":
		return authStart()
	case "auth-poll":
		if len(args) != 2 {
			return 2
		}
		return authPoll(args[1])
	case "auth-status":
		return authStatus()
	case "auth-logout":
		return authLogout()
	case "auth-token":
		if len(args) != 2 {
			return 2
		}
		return authSaveToken(args[1])
	default:
		return 2
	}
}

func runRequest() int {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxRequest+1))
	if err != nil || len(data) > maxRequest {
		emitError("0", "invalid_request", "request is invalid")
		return 1
	}
	var req request
	if err := json.Unmarshal(data, &req); err != nil || req.Type != "request" || req.Protocol != protocolV1 {
		emitError("0", "invalid_request", "request is invalid")
		return 1
	}
	if req.ID == "" {
		req.ID = "0"
	}
	if !validRequestID(req.ID) {
		emitError("0", "invalid_request", "request is invalid")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var result any
	switch req.Action {
	case "library.search":
		result, err = search(ctx, req)
	case "library.import_url":
		result, err = importURL(ctx, req)
	default:
		err = failure{code: "unsupported_action", message: "action is not supported"}
	}
	if err != nil {
		var f failure
		if errors.As(err, &f) {
			emitError(req.ID, f.code, f.message)
		} else if errors.Is(ctx.Err(), context.Canceled) {
			emitError(req.ID, "cancelled", "operation cancelled")
		} else {
			emitError(req.ID, "internal", "plugin failed")
		}
		return 1
	}
	if emit(map[string]any{
		"type": "result", "protocol": protocolV1, "id": req.ID, "result": result,
	}) != 0 {
		return 1
	}
	return 0
}

func search(ctx context.Context, req request) (any, error) {
	query := strings.TrimSpace(req.Input.Query)
	if query == "" {
		return nil, failure{code: "invalid_request", message: "query is required"}
	}
	limit := req.Input.Limit
	if limit == 0 {
		limit = defaultLimit
	}
	if limit < 1 || limit > 20 {
		return nil, failure{code: "invalid_request", message: "limit is invalid"}
	}
	client, err := newClient()
	if err != nil {
		return nil, err
	}
	found, err := client.Search(ctx, query, "all", 0)
	if err != nil {
		return nil, yandexFailure(err, "search")
	}
	tracks := trackRows(found.Tracks)
	albums := albumRows(found.Albums)
	artists := artistRows(found.Artists)
	artistN, albumN, trackN := searchShare(limit, len(artists), len(albums), len(tracks))
	items := make([]map[string]any, 0, artistN+albumN+trackN)
	items = append(items, artists[:artistN]...)
	items = append(items, albums[:albumN]...)
	items = append(items, tracks[:trackN]...)
	return map[string]any{"items": items}, nil
}

// searchShare keeps artists and albums in the result instead of letting tracks
// consume the whole limit. Spare slots fall through to tracks, then albums.
func searchShare(limit, artists, albums, tracks int) (int, int, int) {
	if limit < 1 {
		return 0, 0, 0
	}
	wantArtist, wantAlbum := 0, 0
	switch {
	case limit >= 12:
		wantArtist, wantAlbum = 4, 4
	case limit >= 6:
		wantArtist, wantAlbum = 2, 2
	case limit >= 3:
		wantArtist, wantAlbum = 1, 1
	}
	a := min(artists, wantArtist)
	b := min(albums, wantAlbum)
	if a+b > limit {
		overflow := a + b - limit
		cut := min(b, overflow)
		b -= cut
		overflow -= cut
		a -= min(a, overflow)
	}
	t := min(tracks, limit-a-b)
	left := limit - a - b - t
	if left > 0 && tracks > t {
		add := min(left, tracks-t)
		t += add
		left -= add
	}
	if left > 0 && albums > b {
		add := min(left, albums-b)
		b += add
		left -= add
	}
	if left > 0 && artists > a {
		a += min(left, artists-a)
	}
	return a, b, t
}

func trackRows(tracks []yandex.Track) []map[string]any {
	rows := make([]map[string]any, 0, len(tracks))
	for _, track := range tracks {
		title := protocolText(yandex.TrackTitle(track))
		if strings.TrimSpace(string(track.ID)) == "" || title == "" {
			continue
		}
		row := map[string]any{
			"title": title,
			"url":   "https://music.yandex.ru/track/" + url.PathEscape(string(track.ID)),
			"kind":  "track",
		}
		if artist := artistNames(track.Artists); artist != "" {
			row["artist"] = artist
		}
		if album := firstAlbumTitle(track); album != "" {
			row["album"] = album
		}
		if track.DurationMs > 0 {
			seconds := int(track.DurationMs / 1000)
			if seconds <= 864000 {
				row["duration"] = seconds
			}
		}
		if cover := trackCover(track); cover != "" {
			row["cover"] = cover
		}
		rows = append(rows, row)
	}
	return rows
}

func albumRows(albums []yandex.Album) []map[string]any {
	rows := make([]map[string]any, 0, len(albums))
	for _, album := range albums {
		title := protocolText(yandex.AlbumTitle(album))
		if strings.TrimSpace(string(album.ID)) == "" || title == "" {
			continue
		}
		row := map[string]any{
			"title": title,
			"url":   "https://music.yandex.ru/album/" + url.PathEscape(string(album.ID)),
			"kind":  "album",
		}
		if artist := artistNames(album.Artists); artist != "" {
			row["artist"] = artist
		}
		if album.CoverURI != "" {
			row["cover"] = yandex.CoverURL(album.CoverURI, "200x200")
		}
		rows = append(rows, row)
	}
	return rows
}

func artistRows(artists []yandex.Artist) []map[string]any {
	rows := make([]map[string]any, 0, len(artists))
	for _, artist := range artists {
		name := protocolText(artist.Name)
		if strings.TrimSpace(string(artist.ID)) == "" || name == "" {
			continue
		}
		row := map[string]any{
			"title": name,
			"url":   "https://music.yandex.ru/artist/" + url.PathEscape(string(artist.ID)),
			"kind":  "artist",
		}
		if artist.Cover != nil && artist.Cover.URI != "" {
			row["cover"] = yandex.CoverURL(artist.Cover.URI, "200x200")
		}
		rows = append(rows, row)
	}
	return rows
}

func firstAlbumTitle(track yandex.Track) string {
	for _, album := range track.Albums {
		if title := protocolText(yandex.AlbumTitle(album)); title != "" {
			return title
		}
	}
	return ""
}

func importLabel(track yandex.Track) string {
	title := protocolText(yandex.TrackTitle(track))
	if title == "" {
		title = "Трек"
	}
	label := title
	if artist := artistNames(track.Artists); artist != "" {
		label = artist + " — " + title
	}
	if album := firstAlbumTitle(track); album != "" && album != title {
		label += " · " + album
	}
	if label = protocolText(label); label != "" {
		return label
	}
	return "Трек"
}

func importURL(ctx context.Context, req request) (any, error) {
	media, err := parseMediaURL(req.Input.URL)
	if err != nil {
		return nil, failure{code: "unsupported_url", message: "URL is not a supported Yandex Music link"}
	}
	client, err := newClient()
	if err != nil {
		return nil, err
	}
	items, err := resolve(ctx, client, media)
	if err != nil {
		return nil, yandexFailure(err, "import")
	}
	if len(items) == 0 {
		return nil, failure{code: "download_failed", message: "no available tracks were found"}
	}
	if len(items) > maxItems {
		items = items[:maxItems]
	}

	root, destDir, err := destination(req.Input.Library, req.Input.DestDir)
	if err != nil {
		return nil, failure{code: "write_failed", message: "library destination is unavailable"}
	}
	downloader := &yandex.Downloader{
		HTTP:   client.HTTP,
		FFmpeg: firstNonEmpty(os.Getenv("MUSIK_FFMPEG"), "ffmpeg"),
	}
	if client.SignKey == "" {
		return nil, failure{code: "internal", message: "Не задан ключ подписи Яндекс Музыки"}
	}
	progressItems := make([]map[string]any, len(items))
	for i, item := range items {
		progressItems[i] = map[string]any{"title": importLabel(item.track), "status": "pending"}
	}
	emitProgress(req.ID, 0, "download", "Готовим загрузку", progressItems)

	paths := make([]string, 0, len(items))
	var lastErr error
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, failure{code: "cancelled", message: "operation cancelled"}
		}
		progressItems[i]["status"] = "running"
		progressItems[i]["pct"] = 0
		emitProgress(req.ID, float64(i)*100/float64(len(items)), "download",
			fmt.Sprintf("Загрузка %d из %d", i+1, len(items)), progressItems)
		if item.track.Available != nil && !*item.track.Available {
			progressItems[i]["status"] = "error"
			delete(progressItems[i], "pct")
			lastErr = errors.New("track unavailable")
			continue
		}
		rel, saveErr := downloader.Save(ctx, client, root, item.track, item.place, quality())
		if saveErr != nil && !errors.Is(saveErr, yandex.ErrExists) {
			lastErr = saveErr
			progressItems[i]["status"] = "error"
			delete(progressItems[i], "pct")
			continue
		}
		progressItems[i]["status"] = "done"
		progressItems[i]["pct"] = 100
		paths = append(paths, path.Join(destDir, filepath.ToSlash(rel)))
		emitProgress(req.ID, float64(i+1)*100/float64(len(items)), "download",
			fmt.Sprintf("Загрузка %d из %d", i+1, len(items)), progressItems)
	}
	if len(paths) == 0 {
		if ctx.Err() != nil {
			return nil, failure{code: "cancelled", message: "operation cancelled"}
		}
		if lastErr != nil {
			return nil, yandexFailure(lastErr, "import")
		}
		return nil, failure{code: "download_failed", message: "no tracks were imported"}
	}
	emitProgress(req.ID, 100, "write", "Готово", progressItems)
	return map[string]any{"paths": paths}, nil
}

type mediaRef struct {
	kind    string
	id      string
	albumID string
}

func parseMediaURL(raw string) (mediaRef, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return mediaRef{}, errors.New("invalid URL")
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "music.yandex.ru", "music.yandex.com", "music.yandex.by", "music.yandex.kz", "yandex.ru":
	default:
		return mediaRef{}, errors.New("unsupported host")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 2 {
		switch parts[0] {
		case "track":
			if numericID(parts[1]) {
				return mediaRef{kind: "track", id: parts[1]}, nil
			}
		case "album":
			if !numericID(parts[1]) {
				break
			}
			if len(parts) >= 4 && parts[2] == "track" && numericID(parts[3]) {
				return mediaRef{kind: "track", id: parts[3], albumID: parts[1]}, nil
			}
			return mediaRef{kind: "album", id: parts[1]}, nil
		case "artist":
			if numericID(parts[1]) {
				return mediaRef{kind: "artist", id: parts[1]}, nil
			}
		}
	}
	return mediaRef{}, errors.New("unsupported Yandex Music URL")
}

func resolve(ctx context.Context, client *yandex.Client, ref mediaRef) ([]mediaItem, error) {
	switch ref.kind {
	case "track":
		tracks, err := client.Tracks(ctx, []string{ref.id})
		if err != nil {
			return nil, err
		}
		if len(tracks) == 0 {
			return nil, errors.New("track not found")
		}
		track := tracks[0]
		place := yandex.PlacementFor(track, nil)
		if ref.albumID != "" {
			if album, err := client.AlbumWithTracks(ctx, ref.albumID); err == nil {
				if album.ID != "" {
					place = placementInAlbum(track, album)
				}
			}
		}
		return []mediaItem{{track: track, place: place}}, nil
	case "album":
		album, err := client.AlbumWithTracks(ctx, ref.id)
		if err != nil {
			return nil, err
		}
		return albumItems(album), nil
	case "artist":
		albums, err := client.ArtistAlbums(ctx, ref.id)
		if err != nil {
			return nil, err
		}
		var out []mediaItem
		for _, album := range albums {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			full, err := client.AlbumWithTracks(ctx, string(album.ID))
			if err != nil {
				continue
			}
			out = append(out, albumItems(full)...)
			if len(out) >= maxItems {
				break
			}
		}
		return out, nil
	default:
		return nil, errors.New("unsupported item")
	}
}

func albumItems(album yandex.Album) []mediaItem {
	var out []mediaItem
	for disc, volume := range album.Volumes {
		for index, track := range volume {
			place := yandex.PlacementFor(track, &album)
			place.Disc = disc + 1
			place.Number = index + 1
			out = append(out, mediaItem{track: track, place: place})
		}
	}
	return out
}

func placementInAlbum(track yandex.Track, album yandex.Album) yandex.Placement {
	for disc, volume := range album.Volumes {
		for index, candidate := range volume {
			if candidate.ID == track.ID {
				place := yandex.PlacementFor(track, &album)
				place.Disc = disc + 1
				place.Number = index + 1
				return place
			}
		}
	}
	return yandex.PlacementFor(track, &album)
}

func destination(libraryRoot, rawDest string) (string, string, error) {
	if !filepath.IsAbs(libraryRoot) {
		return "", "", errors.New("library path must be absolute")
	}
	base, err := filepath.EvalSymlinks(libraryRoot)
	if err != nil {
		return "", "", err
	}
	info, err := os.Stat(base)
	if err != nil || !info.IsDir() {
		return "", "", errors.New("library is unavailable")
	}
	destDir, err := safeDestDir(rawDest)
	if err != nil {
		return "", "", err
	}
	resolved := base
	for _, segment := range strings.Split(destDir, "/") {
		resolved = filepath.Join(resolved, segment)
		info, err := os.Lstat(resolved)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(resolved, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return "", "", err
			}
			info, err = os.Lstat(resolved)
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", errors.New("destination is not a real directory")
		}
	}
	return resolved, destDir, nil
}

func safeDestDir(raw string) (string, error) {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if raw == "" {
		raw = "imports/yandex"
	}
	if strings.HasPrefix(raw, "/") || strings.ContainsRune(raw, 0) {
		return "", errors.New("invalid destination")
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("invalid destination")
	}
	for _, segment := range strings.Split(clean, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, ".") {
			return "", errors.New("invalid destination")
		}
	}
	return clean, nil
}

func desktopSignKey() string {
	if key := strings.TrimSpace(os.Getenv("MUSIK_YANDEX_DESKTOP_SIGN_KEY")); key != "" {
		return key
	}
	return publicDesktopSignKey
}

func newClient() (*yandex.Client, error) {
	token, err := readToken()
	if err != nil || token == "" {
		return nil, failure{code: "internal", message: "Войдите в Яндекс Музыку"}
	}
	return &yandex.Client{
		HTTP:    &http.Client{Timeout: 10 * time.Minute},
		APIURL:  strings.TrimSpace(os.Getenv("MUSIK_YANDEX_API_URL")),
		Token:   token,
		SignKey: desktopSignKey(),
	}, nil
}

func quality() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MUSIK_YANDEX_QUALITY"))) {
	case "hq", "nq":
		return strings.ToLower(strings.TrimSpace(os.Getenv("MUSIK_YANDEX_QUALITY")))
	default:
		return "lossless"
	}
}

func yandexFailure(err error, action string) error {
	if errors.Is(err, yandex.ErrUnauthorized) {
		return failure{code: "internal", message: "Сессия Яндекса устарела — войдите снова"}
	}
	var apiErr *yandex.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnavailableForLegalReasons {
		return failure{code: "internal", message: "Яндекс Музыка недоступна из этой сети"}
	}
	if err != nil && strings.Contains(err.Error(), "signing key") {
		return failure{code: "internal", message: "Не задан MUSIK_YANDEX_DESKTOP_SIGN_KEY"}
	}
	if action == "search" {
		return failure{code: "internal", message: "Поиск в Яндексе не удался"}
	}
	return failure{code: "download_failed", message: "Яндекс не отдал выбранные треки"}
}

func emitProgress(id string, pct float64, phase, message string, items []map[string]any) {
	body := map[string]any{"pct": pct, "phase": phase, "message": message}
	if len(items) > 0 {
		body["items"] = items
	}
	_ = emit(map[string]any{
		"type": "progress", "protocol": protocolV1, "id": id,
		"progress": body,
	})
}

func trackCover(track yandex.Track) string {
	if track.CoverURI != "" {
		return yandex.CoverURL(track.CoverURI, "200x200")
	}
	for _, album := range track.Albums {
		if album.CoverURI != "" {
			return yandex.CoverURL(album.CoverURI, "200x200")
		}
	}
	return ""
}

func tokenPath() (string, error) {
	tokenPath := strings.TrimSpace(os.Getenv("MUSIK_YANDEX_TOKEN_FILE"))
	if tokenPath != "" {
		return tokenPath, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), "token"), nil
}

func readToken() (string, error) {
	path, err := tokenPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", errors.New("empty token")
	}
	return token, nil
}

func writeToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 4096 {
		return errors.New("token is invalid")
	}
	path, err := tokenPath()
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func authStart() int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := &yandex.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	code, err := client.RequestDeviceCode(ctx, "musik")
	if err != nil {
		return emit(map[string]any{"ok": false, "error": "Не удалось начать вход в Яндекс"})
	}
	return emit(map[string]any{
		"ok":               true,
		"user_code":        code.UserCode,
		"device_code":      code.DeviceCode,
		"verification_url": code.VerificationURL,
		"interval":         code.Interval,
		"expires_in":       code.ExpiresIn,
	})
}

func authPoll(deviceCode string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := &yandex.Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
	token, pending, err := client.PollDeviceToken(ctx, deviceCode)
	if err != nil {
		return emit(map[string]any{"ok": false, "status": "error", "error": "Вход отклонён или код устарел"})
	}
	if pending {
		return emit(map[string]any{"ok": true, "status": "pending"})
	}
	if err := writeToken(token); err != nil {
		return emit(map[string]any{"ok": false, "status": "error", "error": "Не удалось сохранить токен"})
	}
	return emit(map[string]any{"ok": true, "status": "authorized"})
}

func authSaveToken(token string) int {
	if err := writeToken(token); err != nil {
		return emit(map[string]any{"ok": false, "error": "Не удалось сохранить токен"})
	}
	return emit(map[string]any{"ok": true, "status": "authorized"})
}

func authLogout() int {
	path, err := tokenPath()
	if err != nil {
		return emit(map[string]any{"ok": false, "error": "Не удалось выйти"})
	}
	_ = os.Remove(path)
	return emit(map[string]any{"ok": true, "connected": false})
}

func authStatus() int {
	out := map[string]any{
		"ok":        true,
		"connected": false,
		"sign_key":  desktopSignKey() != "",
	}
	token, err := readToken()
	if err != nil || token == "" {
		return emit(out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := &yandex.Client{
		HTTP:  &http.Client{Timeout: 20 * time.Second},
		Token: token,
	}
	account, err := client.Account(ctx)
	if err != nil {
		out["connected"] = false
		out["error"] = "Токен отклонён"
		return emit(out)
	}
	out["connected"] = true
	out["login"] = firstNonEmpty(account.DisplayName, account.Login)
	out["has_plus"] = account.HasPlus
	return emit(out)
}

func artistNames(artists []yandex.Artist) string {
	names := make([]string, 0, len(artists))
	for _, artist := range artists {
		if name := protocolText(artist.Name); name != "" {
			names = append(names, name)
		}
	}
	return protocolText(strings.Join(names, ", "))
}

func protocolText(value string) string {
	var b strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(value) {
		if r == '\n' || r == '\r' || r == '\t' {
			r = ' '
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= 500 {
			break
		}
	}
	return strings.TrimSpace(strings.ToValidUTF8(b.String(), ""))
}

func numericID(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validRequestID(value string) bool {
	if value == "" || len(value) > 128 || !utf8.ValidString(value) {
		return false
	}
	for i, r := range value {
		valid := r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("._:-", r)
		if !valid || (i == 0 && !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func emitError(id, code, message string) {
	if id == "" {
		id = "0"
	}
	_ = emit(map[string]any{
		"type": "error", "protocol": protocolV1, "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

func emit(value any) int {
	if err := json.NewEncoder(os.Stdout).Encode(value); err != nil {
		return 1
	}
	return 0
}
