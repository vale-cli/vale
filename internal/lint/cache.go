package lint

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
)

// A ResultCache keeps the alerts linting each file found, so that a file
// that hasn't changed is not linted again.
//
// A file's path and text are the key its alerts are kept under. Everything
// else they depend on is the digest the caller gives, which names the file
// the results are kept in.
type ResultCache struct {
	path string

	mu    sync.Mutex
	had   map[[sha256.Size]byte][]kept // from the last run
	have  map[[sha256.Size]byte][]kept // of this run's files
	fresh bool                         // a result this run was not in had
}

// OpenCache reads the results kept in dir under digest, or starts with
// none when there are none to read.
func OpenCache(dir, digest string) *ResultCache {
	c := &ResultCache{
		path: filepath.Join(dir, digest+".gob.gz"),
		had:  map[[sha256.Size]byte][]kept{},
		have: map[[sha256.Size]byte][]kept{},
	}
	prune(dir, c.path)
	if f, err := os.Open(c.path); err == nil {
		defer f.Close()
		// Packed: an alert's rule, message and link are written out for
		// each one, and a page of them is mostly the same few strings.
		z, zerr := gzip.NewReader(bufio.NewReader(f))
		if zerr != nil || gob.NewDecoder(z).Decode(&c.had) != nil {
			c.had = map[[sha256.Size]byte][]kept{}
		}
	}
	return c
}

// unused is how long results nobody has read are kept.
const unused = 30 * 24 * time.Hour

// prune marks the results at path as read now, and removes the others in
// dir that have not been read in a month: each configuration, and each
// change to one, has results of its own, and nothing else removes them.
func prune(dir, path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	names, _ := filepath.Glob(filepath.Join(dir, "*.gob*"))
	for _, name := range names {
		if info, err := os.Stat(name); err == nil && name != path && now.Sub(info.ModTime()) > unused {
			os.Remove(name) //nolint:errcheck // it is tried again next run
		}
	}
}

// key names a file by its path and its bytes as read: the path because a
// section of the configuration may apply to one file and not another.
func (c *ResultCache) key(path string, raw []byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(filepath.ToSlash(path)))
	h.Write([]byte{0})
	h.Write(raw)
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// restore gives f the alerts an earlier run found for it, and reports
// whether one had.
func (c *ResultCache) restore(key [sha256.Size]byte, f *core.File) bool {
	c.mu.Lock()
	alerts, ok := c.had[key]
	if ok {
		c.have[key] = alerts
	}
	c.mu.Unlock()
	if ok {
		f.Alerts = make([]core.Alert, len(alerts))
		for i, k := range alerts {
			f.Alerts[i] = k.alert()
		}
	}
	return ok
}

// keep records what linting f found.
func (c *ResultCache) keep(key [sha256.Size]byte, f *core.File) {
	alerts := make([]kept, len(f.Alerts))
	for i, a := range f.Alerts {
		alerts[i] = keepAlert(a)
	}
	c.mu.Lock()
	c.have[key], c.fresh = alerts, true
	c.mu.Unlock()
}

// Save writes down this run's results, and only those. It writes beside
// the file it replaces and moves over it, so a run cut short loses the new
// results and not the old.
func (c *ResultCache) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.fresh && len(c.have) == len(c.had) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), "*.tmp")
	if err != nil {
		return err
	}
	out := bufio.NewWriter(tmp)
	z, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err = gob.NewEncoder(z).Encode(c.have); err == nil {
		err = z.Close()
	}
	if err == nil {
		err = out.Flush()
	}
	if err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), c.path)
}

// kept is an alert as it is written down. What is written loses the
// difference between a list that is empty and one that is missing, which
// JSON output shows, so Empty records the lists that were empty.
type kept struct {
	Alert core.Alert
	Empty uint8
}

// lists are the lists of an alert, in the order of Empty's bits.
func lists(a *core.Alert) []any {
	return []any{&a.Action.Params, &a.Suggestions, &a.Groups, &a.Span, &a.Offset, &a.BlockSpan}
}

func keepAlert(a core.Alert) kept {
	k := kept{Alert: a}
	for i, list := range lists(&a) {
		switch l := list.(type) {
		case *[]string:
			if *l != nil && len(*l) == 0 {
				k.Empty |= 1 << i
			}
		case *[]int:
			if *l != nil && len(*l) == 0 {
				k.Empty |= 1 << i
			}
		}
	}
	return k
}

func (k kept) alert() core.Alert {
	a := k.Alert
	for i, list := range lists(&a) {
		if k.Empty&(1<<i) == 0 {
			continue
		}
		switch l := list.(type) {
		case *[]string:
			*l = []string{}
		case *[]int:
			*l = []int{}
		}
	}
	return a
}

// Digest names everything but the file itself that a result depends on.
func Digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// cacheable reports whether the alerts of a file with this extension
// depend on nothing but its bytes and what the digest covers. A DITA or
// XML file is converted by a tool that reads other files, and `--built`
// names a page read in the file's place.
func (l *Linter) cacheable(ext string) bool {
	if l.BlockHook != nil || l.RuleHook != nil || l.Manager.Config.Flags.Built != "" {
		return false
	}
	switch ext {
	case ".dita", ".xml":
		return false
	}
	return true
}
