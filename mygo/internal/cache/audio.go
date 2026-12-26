package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/qier222/YesPlayMusic/mygo/internal/model"
)

// Audio keeps streamed songs on disk: each is downloaded once, then played
// from the file while it is good. A key is "source@account/id"; what comes
// before the first slash is a folder of its own, so accounts don't mix (a
// preview from before signing in won't stand in for the full song after).
// Files past their lifetime go, then those played longest ago, until the
// cache is under its size. Its methods may be called from any goroutine.
type Audio struct {
	Dir      string
	MaxBytes int64
	TTL      time.Duration // how long a file is good
	// IdleTimeout is the longest wait for the response or between two of its
	// chunks; past it the download is given up for this time.
	IdleTimeout time.Duration
	Now         func() time.Time
	Client      *http.Client

	// Grew is called after a song is kept, for what trims the cache with
	// others; without it the cache trims itself.
	Grew func()

	dirMu    sync.RWMutex
	mu       sync.Mutex
	inflight map[string]*download
	trimming atomic.Bool
	// gen counts invalidations: a download started before one is not kept.
	gen uint64
	// dropped are the invalidations since adopting began: what they match is
	// not adopted. Nil while nothing is adopted.
	dropped []func(key string) bool
}

type download struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error // set before done closes
}

// errInvalidated is a download of a song invalidated while it came.
var errInvalidated = errors.New("audio cache: invalidated while downloading")

// audioVersion changes with the layout on disk; files of another are stale.
const audioVersion = 1

// SetMaxBytes changes the cap of the cache, 0 for none; it holds from the
// next pruning.
func (a *Audio) SetMaxBytes(n int64) {
	a.setLimit(n)
	a.TrimSoon()
}

func (a *Audio) setLimit(n int64) {
	a.mu.Lock()
	a.MaxBytes = n
	a.mu.Unlock()
}

func (a *Audio) dir() string { a.dirMu.RLock(); defer a.dirMu.RUnlock(); return a.Dir }

// SetDir moves the cache to cacheDir, leaving what it kept behind.
func (a *Audio) SetDir(cacheDir string) {
	a.dirMu.Lock()
	a.Dir = filepath.Join(cacheDir, "audio")
	a.dirMu.Unlock()
}

// NewAudio returns the audio cache in cacheDir: 5 GB, a month a file.
func NewAudio(cacheDir string) *Audio {
	return &Audio{Dir: filepath.Join(cacheDir, "audio"), MaxBytes: 5 << 30, TTL: 30 * 24 * time.Hour, IdleTimeout: time.Minute}
}

type audioMeta struct {
	Version   int       `json:"version"`
	Key       string    `json:"key"`
	File      string    `json:"file"`
	Saved     time.Time `json:"saved"`
	Type      string    `json:"type"`
	Quality   string    `json:"quality"`
	BitRate   int       `json:"bitRate"`
	Size      int       `json:"size"`
	Peak      float64   `json:"peak"`
	Gain      float64   `json:"gain"`
	AlbumPeak float64   `json:"albumPeak"`
	AlbumGain float64   `json:"albumGain"`
}

// Cacheable reports whether a stream can be kept: a single file on the web,
// not a playlist of pieces as HLS and DASH are.
func Cacheable(s *model.AudioStream) bool {
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	t := strings.ToLower(s.Type)
	ext := strings.ToLower(path.Ext(u.Path))
	return t != "hls" && t != "dash" && ext != ".m3u8" && ext != ".mpd"
}

func (a *Audio) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Audio) client() *http.Client {
	if a.Client != nil {
		return a.Client
	}
	return http.DefaultClient
}

func hashed(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:12])
}

func (a *Audio) metaPath(key string) string {
	ns, _, _ := strings.Cut(key, "/")
	return filepath.Join(a.dir(), hashed(ns)[:8], hashed(key)+".json")
}

func (a *Audio) readMeta(file string) (*audioMeta, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var m audioMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, ErrUnrecognized
	}
	// Metadata is data, not authority to remove a path. Both names must
	// belong to this exact key and bucket, even on expiry or invalidation.
	ns, _, _ := strings.Cut(m.Key, "/")
	id := hashed(m.Key)
	if m.Key == "" || filepath.Base(filepath.Dir(file)) != hashed(ns)[:8] ||
		filepath.Base(file) != id+".json" || !strings.HasPrefix(m.File, id+".") ||
		!audioName.MatchString(m.File) || strings.EqualFold(m.File, id+".json") {
		return nil, ErrUnrecognized
	}
	return &m, nil
}

// Get is the kept song of key, as a stream from its file, and touches it as
// played.
func (a *Audio) Get(key string) (*model.AudioStream, bool) {
	return a.get(key, true)
}

// Has reports whether the song of key is kept, without counting it as
// played: what is only looked at must not outlast what is listened to.
func (a *Audio) Has(key string) bool {
	_, ok := a.get(key, false)
	return ok
}

func (a *Audio) get(key string, play bool) (*model.AudioStream, bool) {
	mp := a.metaPath(key)
	dir := filepath.Dir(filepath.Dir(mp))
	if CheckFile(dir, mp) != nil {
		return nil, false
	}
	m, err := a.readMeta(mp)
	if err != nil || m.Key != key {
		return nil, false
	}
	audio := filepath.Join(filepath.Dir(mp), m.File)
	if regular(audio) != nil {
		return nil, false
	}
	if m.Version != audioVersion || a.now().Sub(m.Saved) > a.TTL {
		_ = RemoveFile(dir, audio)
		_ = RemoveFile(dir, mp)
		return nil, false
	}
	if _, err := os.Stat(audio); err != nil {
		_ = RemoveFile(dir, mp)
		return nil, false
	}
	if play {
		t := time.Now()
		_ = os.Chtimes(audio, t, t)
	}
	return &model.AudioStream{
		URL: model.FileURL(audio), Type: m.Type, Quality: m.Quality,
		BitRate: m.BitRate, Size: m.Size, Peak: m.Peak, Gain: m.Gain, AlbumPeak: m.AlbumPeak, AlbumGain: m.AlbumGain,
		Headers: map[string]string{},
	}, true
}

// extension is the file name extension for a stream.
func extension(s *model.AudioStream) string {
	if u, err := url.Parse(s.URL); err == nil {
		if e := strings.TrimPrefix(strings.ToLower(path.Ext(u.Path)), "."); e != "" && len(e) <= 5 {
			return e
		}
	}
	if t := strings.ToLower(s.Type); t != "" && len(t) <= 5 && !strings.ContainsAny(t, `/\.`) {
		return t
	}
	return "audio"
}

// Cache downloads a stream for key. Two asks for one key share a download.
// A failed one leaves nothing behind, and can be tried again.
func (a *Audio) Cache(key string, s *model.AudioStream) error {
	return a.CacheWith(context.Background(), key, s)
}

// CacheWith is Cache, given up when ctx is done.
func (a *Audio) CacheWith(parent context.Context, key string, s *model.AudioStream) error {
	if !Cacheable(s) {
		return errors.New("audio cache: stream can't be kept")
	}
	a.mu.Lock()
	if a.inflight == nil {
		a.inflight = map[string]*download{}
	}
	if d, ok := a.inflight[key]; ok {
		a.mu.Unlock()
		<-d.done
		return d.err
	}
	ctx, cancel := context.WithCancel(parent)
	d := &download{done: make(chan struct{}), cancel: cancel}
	a.inflight[key] = d
	gen, limit := a.gen, a.MaxBytes
	a.mu.Unlock()
	var err error
	defer func() {
		a.mu.Lock()
		delete(a.inflight, key)
		a.mu.Unlock()
		cancel()
		d.err = err
		close(d.done)
	}()
	err = a.download(ctx, key, s, gen, limit)
	if err == nil {
		a.TrimSoon()
	}
	return err
}

// TrimSoon trims the cache off the calling goroutine, unless a trim runs.
func (a *Audio) TrimSoon() {
	if a.Grew != nil {
		a.Grew()
		return
	}
	if !a.trimming.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.trimming.Store(false)
		a.Trim()
	}()
}

// Cancel stops the download of key, if one runs.
func (a *Audio) Cancel(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if d, ok := a.inflight[key]; ok {
		d.cancel()
	}
}

// Wait waits for the download of key, if one runs.
func (a *Audio) Wait(key string) {
	a.mu.Lock()
	d, ok := a.inflight[key]
	a.mu.Unlock()
	if ok {
		<-d.done
	}
}

// Downloading reports whether key is being downloaded.
func (a *Audio) Downloading(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.inflight[key]
	return ok
}

func (a *Audio) download(ctx context.Context, key string, s *model.AudioStream, gen uint64, limit int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := a.IdleTimeout
	if idle <= 0 {
		idle = time.Minute
	}
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := a.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("audio cache: HTTP %d", resp.StatusCode)
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return errors.New("audio cache: got a web page")
	}
	// A song larger than the whole cache would only push everything out.
	tooBig := errors.New("audio cache: larger than the cache")
	if limit > 0 && resp.ContentLength > limit {
		return tooBig
	}
	mp := a.metaPath(key)
	name := audioFilename(key, extension(s))
	audio := filepath.Join(filepath.Dir(mp), name)
	if err := a.prepareAudio(mp, audio); err != nil {
		return err
	}
	tmp := audio + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	var written int64
	_, err = io.CopyBuffer(f, readerFunc(func(p []byte) (int, error) {
		n, err := resp.Body.Read(p)
		timer.Reset(idle)
		if written += int64(n); limit > 0 && written > limit {
			return n, tooBig
		}
		return n, err
	}), buf)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = a.prepareAudio(mp, audio)
	}
	if err == nil {
		err = os.Rename(tmp, audio)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	m := audioMeta{Version: audioVersion, Key: key, File: name, Saved: a.now(), Type: s.Type, Quality: s.Quality,
		BitRate: s.BitRate, Size: s.Size, Peak: s.Peak, Gain: s.Gain, AlbumPeak: s.AlbumPeak, AlbumGain: s.AlbumGain}
	b, _ := json.Marshal(m)
	if err := writeNew(mp+".tmp", b); err != nil {
		_ = os.Remove(audio)
		return err
	}
	// Kept under the lock, so an invalidation is either after it, and
	// finds it, or before it, and it is dropped.
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gen != gen {
		_ = os.Remove(mp + ".tmp")
		_ = os.Remove(audio)
		return errInvalidated
	}
	return os.Rename(mp+".tmp", mp)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

type audioFile struct {
	path     string
	size     int64
	modified time.Time
}

var (
	audioName = regexp.MustCompile(`^[0-9a-f]{24}\.[a-zA-Z0-9]{1,8}$`)
	// A complete entry can have a source-specific extension. Without its
	// metadata only reclaim the ordinary media formats and partial writes.
	orphanName = regexp.MustCompile(`^[0-9a-f]{24}\.(?i:audio|mp3|flac|m4a|mp4|aac|ogg|opus|wav|aif|aiff|aifc|ape|webm|wma)$`)
)

func audioFilename(key, ext string) string {
	id := hashed(key)
	if !audioName.MatchString(id+"."+ext) || strings.EqualFold(ext, "json") {
		ext = "audio"
	}
	return id + "." + ext
}

func (a *Audio) prepareAudio(mp, audio string) error {
	if err := CheckFile(filepath.Dir(filepath.Dir(mp)), mp); err != nil {
		return err
	}
	if err := regular(audio); err != nil {
		return err
	}
	m, err := a.readMeta(mp)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(audio); err == nil && (m == nil || m.File != filepath.Base(audio)) {
		return ErrUnrecognized
	}
	return os.MkdirAll(filepath.Dir(mp), 0o755)
}

func writeNew(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func visitAudio(dir string, visit func(audioFile) error) error {
	return VisitFiles(dir, true, func(path string, st os.FileInfo) error {
		if !audioName.MatchString(strings.TrimSuffix(st.Name(), ".tmp")) {
			return ErrUnrecognized
		}
		return visit(audioFile{path, st.Size(), st.ModTime()})
	})
}

// entries are the kept songs with their sizes, and orphans: files without a
// description of their song.
func (a *Audio) entries(dir string) (kept map[string][]audioFile, orphans []audioFile, err error) {
	kept = map[string][]audioFile{}
	var media []audioFile
	err = visitAudio(dir, func(f audioFile) error {
		if !strings.HasSuffix(f.path, ".json") {
			media = append(media, f)
			return nil
		}
		m, err := a.readMeta(f.path)
		if err != nil {
			return err
		}
		audio := filepath.Join(filepath.Dir(f.path), m.File)
		kept[audio] = []audioFile{f}
		return nil
	})
	for _, f := range media {
		if _, ok := kept[f.path]; ok {
			kept[f.path] = append(kept[f.path], f)
		} else if strings.HasSuffix(f.path, ".tmp") || orphanName.MatchString(filepath.Base(f.path)) {
			orphans = append(orphans, f)
		} else if err == nil {
			err = ErrUnrecognized
		}
	}
	return kept, orphans, err
}

// Size is the bytes the cache takes.
func (a *Audio) Size() int64 {
	var n int64
	songs, orphans, _ := a.entries(a.dir())
	for _, files := range songs {
		for _, f := range files {
			n += f.size
		}
	}
	for _, f := range orphans {
		n += f.size
	}
	return n
}

// fresh is how long a file is safe from trimming after it is written: a song
// lands before its description.
const fresh = time.Minute

// coming tells if file is of a song being downloaded or adopted. The copy of an
// old one is old from the start.
func (a *Audio) coming(file string) bool {
	name, _, _ := strings.Cut(filepath.Base(file), ".")
	a.mu.Lock()
	defer a.mu.Unlock()
	for key := range a.inflight {
		if hashed(key) == name {
			return true
		}
	}
	return false
}

// Trim deletes stale files, then the songs played longest ago until the cache
// is under its size. Songs written in the last minute stay.
func (a *Audio) Trim() {
	dir := a.dir()
	kept, orphans, _ := a.entries(dir)
	for _, f := range orphans {
		// Its description may have come since the folder was listed.
		meta := strings.TrimSuffix(f.path, filepath.Ext(f.path)) + ".json"
		if time.Since(f.modified) > fresh && (meta == f.path || !exists(meta)) && !a.coming(f.path) {
			_ = RemoveFile(dir, f.path)
		}
	}
	type song struct {
		files    []audioFile
		size     int64
		played   time.Time
		expired  bool
		recently bool
	}
	var songs []song
	var total int64
	for audio, files := range kept {
		s := song{files: files}
		for _, f := range files {
			s.size += f.size
			if f.path == audio {
				s.played = f.modified
				s.recently = time.Since(f.modified) < fresh
			} else if m, err := a.readMeta(f.path); err != nil || m.Version != audioVersion || a.now().Sub(m.Saved) > a.TTL {
				s.expired = true
			}
		}
		if len(files) < 2 && !exists(audio) {
			s.expired = true // its song is gone
		}
		songs = append(songs, s)
		total += s.size
	}
	remove := func(s song) {
		for _, f := range s.files {
			_ = RemoveFile(dir, f.path)
		}
		total -= s.size
	}
	songs = slices.DeleteFunc(songs, func(s song) bool {
		if s.expired {
			remove(s)
		}
		return s.expired
	})
	slices.SortFunc(songs, func(x, y song) int { return x.played.Compare(y.played) })
	a.mu.Lock()
	limit := a.MaxBytes
	a.mu.Unlock()
	for _, s := range songs {
		// A cap of 0 is none.
		if limit <= 0 || total <= limit {
			break
		}
		if !s.recently {
			remove(s)
		}
	}
}

// Invalidate deletes the songs whose keys start with prefix.
func (a *Audio) Invalidate(prefix string) {
	a.InvalidateWhere(func(k string) bool { return strings.HasPrefix(k, prefix) })
}

// InvalidateWhere deletes the songs whose keys match.
func (a *Audio) InvalidateWhere(match func(key string) bool) {
	a.mu.Lock()
	a.gen++
	a.drop(match)
	a.mu.Unlock()
	dir := a.dir()
	_ = visitAudio(dir, func(f audioFile) error {
		p := f.path
		if !strings.HasSuffix(p, ".json") {
			return nil
		}
		if m, err := a.readMeta(p); err == nil && match(m.Key) {
			_ = RemoveFile(dir, filepath.Join(filepath.Dir(p), m.File))
			_ = RemoveFile(dir, p)
		}
		return nil
	})
}
