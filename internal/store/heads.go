package store

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nd2204/kith/internal/change"
)

// headsVersion is the layout of cache/<project>/<log>/heads:
//
//	kith-heads 1
//	<number of Changes in the log>
//	<head hash>        one per line, ascending
//
// A file with another version, or whose count disagrees with the Change
// files on disk, is rebuilt from the log.
const headsVersion = 1

type headSet struct {
	count  int
	hashes []change.Hash
}

// add returns the heads after c joins the log: c replaces its parents.
func (hs headSet) add(c change.Change) headSet {
	parents := c.Header().Parents
	out := headSet{count: hs.count + 1}
	for _, h := range hs.hashes {
		if !slices.Contains(parents, h) {
			out.hashes = append(out.hashes, h)
		}
	}
	out.hashes = append(out.hashes, c.Hash())
	sortHashes(out.hashes)
	return out
}

// heads loads the heads cache, rebuilding it when it is missing, of an
// unknown version or stale. The caller holds the lock.
func (l *Log) heads() (headSet, error) {
	files, err := l.changeFiles()
	if err != nil {
		return headSet{}, err
	}
	if hs, ok := l.readHeads(); ok && hs.count == len(files) {
		return hs, nil
	}
	hs, err := l.rebuildHeads(files)
	if err != nil {
		return headSet{}, err
	}
	return hs, l.writeHeads(hs)
}

func (l *Log) headsPath() string { return filepath.Join(l.cache, "heads") }

func (l *Log) readHeads() (headSet, bool) {
	b, err := os.ReadFile(l.headsPath())
	if err != nil {
		return headSet{}, false
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	if !sc.Scan() || sc.Text() != "kith-heads "+strconv.Itoa(headsVersion) {
		return headSet{}, false
	}
	if !sc.Scan() {
		return headSet{}, false
	}
	count, err := strconv.Atoi(sc.Text())
	if err != nil {
		return headSet{}, false
	}
	hs := headSet{count: count}
	for sc.Scan() {
		h, err := change.ParseHash(sc.Text())
		if err != nil {
			return headSet{}, false
		}
		hs.hashes = append(hs.hashes, h)
	}
	return hs, true
}

func (l *Log) writeHeads(hs headSet) error {
	var b strings.Builder
	fmt.Fprintf(&b, "kith-heads %d\n%d\n", headsVersion, hs.count)
	for _, h := range hs.hashes {
		b.WriteString(h.String() + "\n")
	}
	return writeFileAtomic(l.headsPath(), []byte(b.String()))
}

// rebuildHeads recomputes the heads from every Change file in the log.
func (l *Log) rebuildHeads(files []change.Hash) (headSet, error) {
	isParent := map[change.Hash]bool{}
	for _, h := range files {
		c, err := l.Get(h)
		if err != nil {
			return headSet{}, err
		}
		for _, p := range c.Header().Parents {
			isParent[p] = true
		}
	}
	hs := headSet{count: len(files)}
	for _, h := range files {
		if !isParent[h] {
			hs.hashes = append(hs.hashes, h)
		}
	}
	sortHashes(hs.hashes)
	return hs, nil
}

func sortHashes(hs []change.Hash) {
	slices.SortFunc(hs, func(a, b change.Hash) int { return bytes.Compare(a[:], b[:]) })
}
