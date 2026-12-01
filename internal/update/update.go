// Package update fetches kith releases and checks them before they run here
// (PRD 17.4): checksums.txt must carry a signature by a pinned key whose
// trusted comment names the release, and the archive must match it. Only
// `kith self-update` and the Agent's check for a new release use it; no
// other command touches the internet.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nd2204/kith/internal/release"
)

// DefaultURL is where kith releases are published. KITH_RELEASES_URL
// replaces it, as it does for install.sh.
const DefaultURL = "https://github.com/nd2204/kith/releases"

// Size caps on what a release may send, far above what kith publishes.
const (
	maxChecksums = 1 << 20
	maxArchive   = 256 << 20
	maxBinary    = 256 << 20
)

// Source is where releases come from.
type Source struct {
	// URL is the root of the releases, laid out as GitHub does:
	// <URL>/download/<tag>/<asset> and <URL>/latest/download/<asset>.
	URL string
	// Keys are the keys a release must be signed with.
	Keys release.Keys
	// Client fetches; nil means a client that gives up after 5 minutes.
	Client *http.Client
}

// Release is a release whose checksums.txt carries a good signature.
type Release struct {
	// Tag is the release, as its signature names it.
	Tag  string
	src  Source
	base string
	sums []byte
}

// Get fetches the checksums of release tag, or of the latest release when
// tag is empty, and checks their signature. The trusted comment must name
// tag, so an older release served in its place is refused.
func (s Source) Get(ctx context.Context, tag string) (*Release, error) {
	base := strings.TrimRight(s.URL, "/") + "/latest/download"
	if tag != "" {
		base = strings.TrimRight(s.URL, "/") + "/download/" + tag
	}
	sums, err := s.fetch(ctx, base+"/"+release.ChecksumsFile, maxChecksums)
	if err != nil {
		return nil, err
	}
	sig, err := s.fetch(ctx, base+"/"+release.SignatureFile, maxChecksums)
	if err != nil {
		return nil, fmt.Errorf("%w; kith installs only signed releases", err)
	}
	comment, err := s.Keys.Verify(sums, sig)
	if err != nil {
		return nil, err
	}
	signed, ok := strings.CutPrefix(comment, "kith ")
	if !ok || !strings.HasPrefix(signed, "v") || strings.ContainsAny(signed, " \t") {
		return nil, fmt.Errorf("release: the signature names %q, not a kith release", comment)
	}
	if tag != "" && signed != tag {
		return nil, fmt.Errorf("release: asked for %s, but its signature is for %s", tag, signed)
	}
	return &Release{Tag: signed, src: s, base: base, sums: sums}, nil
}

// Binary downloads the archive of target, checks it against the signed
// checksums and returns the kith binary inside.
func (r *Release) Binary(ctx context.Context, target release.Target) ([]byte, error) {
	name := target.Archive()
	want, err := release.Checksum(r.sums, name)
	if err != nil {
		return nil, err
	}
	archive, err := r.src.fetch(ctx, r.base+"/"+name, maxArchive)
	if err != nil {
		return nil, err
	}
	if got := sha256.Sum256(archive); !bytes.Equal(got[:], want) {
		return nil, fmt.Errorf("release: %s does not match the SHA-256 its signed %s lists", name, release.ChecksumsFile)
	}
	if target.OS == "windows" {
		return fromZip(archive, "kith.exe")
	}
	return fromTarGz(archive, "kith")
}

func (s Source) fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", url, limit)
	}
	return body, nil
}

func fromTarGz(archive []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("release: unpacking: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("release: the archive holds no %s", name)
		}
		if err != nil {
			return nil, fmt.Errorf("release: unpacking: %w", err)
		}
		if h.Name == name && h.Typeflag == tar.TypeReg {
			return readAll(tr)
		}
	}
}

func fromZip(archive []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("release: unpacking: %w", err)
	}
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("release: unpacking: %w", err)
		}
		defer rc.Close()
		return readAll(rc)
	}
	return nil, fmt.Errorf("release: the archive holds no %s", name)
}

func readAll(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBinary+1))
	if err != nil {
		return nil, fmt.Errorf("release: unpacking: %w", err)
	}
	if len(b) > maxBinary {
		return nil, errors.New("release: the binary is too large")
	}
	return b, nil
}
