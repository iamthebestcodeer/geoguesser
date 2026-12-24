package flights

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	tarBlock = 512
	peek     = 128 << 10 // bytes read to see what is at some place: mostly enough to meet a file's beginning
	peeks    = 8         // at most, in a row
	at1ce    = 8         // reads under way together
)

// remote is a day's archive, read here and there without the rest. It is a tar of
// a file for each aircraft and, all before or all after those, one for each half
// hour with where everyone was. The aircraft are in 256 folders by the end of their
// address, whose order differs each day.
type remote struct {
	parts []asset
	size  int64

	mu     sync.Mutex
	direct map[string]string // where each part really is, for an hour or so

	heats   map[int]span // the half hours
	folders []mark       // where the folders of some aircraft files are, in order
	above   []above      // some altitudes, from the same files
}

type span struct{ at, size int64 }

// mark is a place where a file begins, and the folder that it is of.
type mark struct {
	at     int64
	folder string
}

// entry is a file in the archive.
type entry struct {
	name string
	at   int64 // where its header is
	size int64
}

func (e entry) body() int64 { return e.at + tarBlock }
func (e entry) next() int64 { return e.body() + (e.size+tarBlock-1)/tarBlock*tarBlock }

// folder is which an aircraft's file is in, or "".
func (e entry) folder() string {
	c := strings.Split(e.name, "/")
	if n := len(c); n >= 3 && c[n-3] == "traces" && len(c[n-2]) == 2 && c[n-1] != "" {
		return c[n-2]
	}
	return ""
}

// aircraft tells whether it is among the aircraft's files.
func (e entry) aircraft() bool { return strings.Contains(e.name, "traces/") }

// heat is which half hour's positions a file has, or -1.
func (e entry) heat() int {
	_, name, ok := strings.Cut(e.name, "heatmap/")
	if num, rest, _ := strings.Cut(name, "."); ok && strings.HasPrefix(rest, "bin") {
		if n, err := strconv.Atoi(num); err == nil && n >= 0 && n < 48 {
			return n
		}
	}
	return -1
}

func newRemote(parts []asset) *remote {
	r := &remote{parts: parts, direct: map[string]string{}}
	for _, p := range parts {
		r.size += p.Size
	}
	return r
}

// open begins reading part of the archive, which has to lie in one asset.
func (r *remote) open(ctx context.Context, url string, from, n int64) (io.ReadCloser, error) {
	r.mu.Lock()
	where := r.direct[url]
	r.mu.Unlock()
	if where == "" {
		where = url
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, where, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, from+n-1))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if res.StatusCode != http.StatusPartialContent {
		res.Body.Close()
		delete(r.direct, url) // it may have run out
		return nil, fmt.Errorf("flight archive: %s", res.Status)
	}
	r.direct[url] = res.Request.URL.String()
	return res.Body, nil
}

// read gets the bytes from one place on, fewer at the end. got hears of each lot.
func (r *remote) read(ctx context.Context, at, n int64, got func(int)) ([]byte, error) {
	n = min(n, r.size-at)
	if n <= 0 {
		return nil, io.EOF
	}
	out := make([]byte, 0, n)
	for fails := 0; int64(len(out)) < n; {
		off, part := at+int64(len(out)), 0
		for off >= r.parts[part].Size {
			off -= r.parts[part].Size
			part++
		}
		body, err := r.open(ctx, r.parts[part].URL, off, min(n-int64(len(out)), r.parts[part].Size-off))
		if err == nil {
			for err == nil {
				var k int
				k, err = body.Read(out[len(out):min(cap(out), len(out)+256<<10)])
				if out = out[:len(out)+k]; k > 0 {
					fails = 0
					if got != nil {
						got(k)
					}
				}
				if int64(len(out)) == n {
					break
				}
			}
			body.Close()
			if err == nil || err == io.EOF && int64(len(out)) == n {
				continue
			}
		}
		if fails++; fails > 5 {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(fails) * time.Second / 2):
		}
	}
	return out, nil
}

// header reads a file's header, if b begins with one.
func header(b []byte, at int64) (entry, bool) {
	if len(b) < tarBlock || string(b[257:262]) != "ustar" {
		return entry{}, false
	}
	text := func(a, z int) string { s, _, _ := strings.Cut(string(b[a:z]), "\x00"); return strings.TrimSpace(s) }
	size := int64(0)
	if s := text(124, 136); s != "" {
		var err error
		if size, err = strconv.ParseInt(s, 8, 64); err != nil {
			return entry{}, false
		}
	}
	// What only looks like one inside of a file does not add up.
	sum := 0
	for i, c := range b[:tarBlock] {
		if i >= 148 && i < 156 {
			c = ' '
		}
		sum += int(c)
	}
	if want, err := strconv.ParseInt(strings.TrimSpace(text(148, 156)), 8, 64); err != nil || int(want) != sum {
		return entry{}, false
	}
	return entry{text(0, 100), at, size}, true
}

// first looks for the first file that begins at some place or a little after.
func (r *remote) first(ctx context.Context, at int64) (entry, bool, error) {
	e, _, ok, err := r.look(ctx, at)
	return e, ok, err
}

// look is first, with what was read from there on.
func (r *remote) look(ctx context.Context, at int64) (entry, []byte, bool, error) {
	at = (at + tarBlock - 1) / tarBlock * tarBlock
	for range peeks {
		b, err := r.read(ctx, at, peek, nil)
		if err == io.EOF {
			break
		}
		if err != nil {
			return entry{}, nil, false, err
		}
		for i := 0; i+tarBlock <= len(b); i += tarBlock {
			if e, ok := header(b[i:], at+int64(i)); ok {
				return e, b[i:], true, nil
			}
		}
		at += peek
	}
	return entry{}, nil, false, nil
}

// each runs fn for 0 to n-1, some together, until one fails.
func each(ctx context.Context, n int, fn func(ctx context.Context, i int) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(n, at1ce) {
		wg.Go(func() {
			for i := range next {
				if err := fn(ctx, i); err != nil {
					stop(err)
				}
			}
		})
	}
	for i := range n {
		select {
		case next <- i:
		case <-ctx.Done():
		}
	}
	close(next)
	wg.Wait()
	return context.Cause(ctx)
}

// findHeats finds where the half hours are.
func (r *remote) findHeats(ctx context.Context) error {
	if r.heats != nil {
		return nil
	}
	heats := map[int]span{}
	// One leads to the next.
	follow := func(at int64) error {
		for range 200 {
			b, err := r.read(ctx, at, tarBlock, nil)
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			e, ok := header(b, at)
			if !ok || e.aircraft() {
				return nil
			}
			if n := e.heat(); n >= 0 {
				heats[n] = span{e.body(), e.size}
			}
			at = e.next()
		}
		return nil
	}
	if err := follow(0); err != nil {
		return err
	}
	if len(heats) == 0 {
		// Then they come after the aircraft: narrow down where those end.
		lo, hi := int64(0), r.size
		for hi-lo > 4*peek {
			mid := (lo + hi) / 2
			e, ok, err := r.first(ctx, mid)
			if err != nil {
				return err
			}
			if ok && e.aircraft() {
				lo = max(e.at, mid)
			} else {
				hi = mid
			}
		}
		for at := lo; at < hi+peeks*peek; {
			e, ok, err := r.first(ctx, at)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			if !e.aircraft() {
				if err := follow(e.at); err != nil {
					return err
				}
				break
			}
			at = e.next()
		}
	}
	if len(heats) == 0 {
		return errNoHeats
	}
	r.heats = heats
	return nil
}

// findFolders finds roughly where each folder of aircraft is.
func (r *remote) findFolders(ctx context.Context) error {
	if r.folders != nil {
		return nil
	}
	const looks = 512 // two to a folder, or so
	from, to := int64(0), r.size
	for _, h := range r.heats {
		if h.at < 1<<20 {
			from = 1 // they come first
		}
	}
	for _, h := range r.heats {
		if from > 0 {
			from = max(from, entry{at: h.at - tarBlock, size: h.size}.next())
		} else {
			to = min(to, h.at)
		}
	}
	marks, heights := make([]mark, looks), make([][]above, looks)
	err := each(ctx, looks, func(ctx context.Context, i int) error {
		e, b, ok, err := r.look(ctx, from+(to-from)*int64(i)/looks)
		if !ok || e.at >= to {
			return err
		}
		marks[i] = mark{e.at, e.folder()}
		for start := e.at; ok && e.next()-start <= int64(len(b)); e, ok = header(b[e.next()-start:], e.next()) {
			heights[i] = append(heights[i], heightsIn(b[e.body()-start:e.body()-start+e.size])...)
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.above = slices.Concat(heights...)
	marks = slices.DeleteFunc(marks, func(m mark) bool { return m.folder == "" })
	r.folders = append(append([]mark{{from, ""}}, marks...), mark{to, ""})
	return nil
}

// folder returns what is between the files around a folder, narrowed down a little.
func (r *remote) folder(ctx context.Context, name string) (from, to int64, err error) {
	l := r.folders
	i := slices.IndexFunc(l, func(m mark) bool { return m.folder == name })
	if i < 0 {
		return 0, 0, fmt.Errorf("flight archive: folder %s was not found", name)
	}
	j := i
	for l[j].folder == name {
		j++
	}
	from, to = l[i-1].at, l[j].at
	// Only find the start. The sequential reader stops as soon as it
	// has its aircraft or sees a file in the next folder. Searching for
	// the end here would add several serial network requests per folder.
	inside := l[i].at
	for inside-from > 1<<20 {
		mid := (from + inside) / 2
		e, ok, err := r.first(ctx, mid)
		if err != nil {
			return 0, 0, err
		}
		if !ok || e.at >= inside {
			break
		}
		if e.folder() == name {
			inside = mid
		} else {
			from = e.at
		}
	}
	return from, to, nil
}
