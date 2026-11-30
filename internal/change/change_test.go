package change_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"testing"

	"github.com/nd2204/kith/internal/change"
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func configHeader() change.Header {
	return change.Header{
		Format:  1,
		Project: change.ProjectID{1, 2, 3},
		Config:  change.ConfigID{4, 5, 6},
		Epoch:   7,
		Parents: []change.Hash{{0xbb}, {0xaa}},
	}
}

func TestNewThenDecodeRoundTrips(t *testing.T) {
	key := newKey(t)
	body := []byte("nonce-and-ciphertext")

	c, err := change.New(configHeader(), body, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if got.Hash() != c.Hash() {
		t.Errorf("hash changed across round trip")
	}
	h := got.Header()
	if h.Format != 1 || h.Project != (change.ProjectID{1, 2, 3}) || h.Config != (change.ConfigID{4, 5, 6}) || h.Epoch != 7 {
		t.Errorf("header fields = %+v", h)
	}
	if !bytes.Equal(h.Author, key.Public().(ed25519.PublicKey)) {
		t.Errorf("author = %x, want the signing key", h.Author)
	}
	// Parents are kept in ascending order, whatever order they were given in.
	if len(h.Parents) != 2 || h.Parents[0] != (change.Hash{0xaa}) || h.Parents[1] != (change.Hash{0xbb}) {
		t.Errorf("parents = %x", h.Parents)
	}
	if !bytes.Equal(got.Body(), body) {
		t.Errorf("body = %q", got.Body())
	}
	if !bytes.Equal(got.HeaderBytes(), c.HeaderBytes()) {
		t.Errorf("header bytes changed across round trip")
	}
	if !got.Readable() {
		t.Errorf("format-1 Change without extensions should be readable")
	}
	if got.IsProject() {
		t.Errorf("Change with a Config id is not a Project Change")
	}
}

// The hash is SHA-256 over the header bytes followed by the body (nonce and
// ciphertext for a Config Change), as PRD 12.2 defines it.
func TestHashCoversHeaderThenBody(t *testing.T) {
	c, err := change.New(configHeader(), []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(append(append([]byte{}, c.HeaderBytes()...), "body"...))
	if c.Hash() != change.Hash(want) {
		t.Errorf("hash = %s, want %x", c.Hash(), want)
	}
}

// Envelope layout from the package doc, used to forge Changes the way an
// attacker holding the bytes could.
func split(b []byte) (header, body, sig []byte) {
	hl := int(binary.BigEndian.Uint32(b))
	header = b[4 : 4+hl]
	rest := b[4+hl:]
	bl := int(binary.BigEndian.Uint32(rest))
	return header, rest[4 : 4+bl], rest[4+bl:]
}

func envelope(header, body, sig []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(header)))
	b = append(b, header...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	return append(b, sig...)
}

func TestDecodeRejectsFlippedHeaderByte(t *testing.T) {
	c, err := change.New(configHeader(), []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	header, body, sig := split(c.Bytes())
	// Every byte of the header is covered: flip each in turn.
	for i := range header {
		forged := bytes.Clone(header)
		forged[i] ^= 0x01
		if _, err := change.Decode(envelope(forged, body, sig)); err == nil {
			t.Errorf("flipping header byte %d was accepted", i)
		}
	}
}

func TestDecodeRejectsFlippedBodyByte(t *testing.T) {
	c, err := change.New(configHeader(), []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	header, body, sig := split(c.Bytes())
	forged := bytes.Clone(body)
	forged[0] ^= 0x01
	if _, err := change.Decode(envelope(header, forged, sig)); err == nil {
		t.Error("flipped body byte was accepted")
	}
}

// A Machine that has the bytes re-signs the same header with its own key: the
// header still names the original author, so the signature does not verify.
func TestDecodeRejectsResignedByAnotherKey(t *testing.T) {
	c, err := change.New(configHeader(), []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	header, body, _ := split(c.Bytes())
	h := c.Hash()
	sig := ed25519.Sign(newKey(t), append([]byte("kith/change/v1"), h[:]...))
	if _, err := change.Decode(envelope(header, body, sig)); err == nil {
		t.Error("Change re-signed by another key was accepted")
	}
}

func TestDecodeRejectsWrongDomainPrefix(t *testing.T) {
	key := newKey(t)
	cases := []struct {
		name   string
		config change.ConfigID
		prefix string
	}{
		{"config change signed as project change", change.ConfigID{1}, "kith/project-change/v1"},
		{"project change signed as config change", change.ConfigID{}, "kith/change/v1"},
		{"no prefix", change.ConfigID{1}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := change.Header{Format: 1, Project: change.ProjectID{9}, Config: tc.config}
			c, err := change.New(hdr, []byte("body"), key)
			if err != nil {
				t.Fatal(err)
			}
			header, body, _ := split(c.Bytes())
			h := c.Hash()
			sig := ed25519.Sign(key, append([]byte(tc.prefix), h[:]...))
			if _, err := change.Decode(envelope(header, body, sig)); err == nil {
				t.Error("signature under the wrong prefix was accepted")
			}
		})
	}
}

func TestProjectChangeRoundTrips(t *testing.T) {
	hdr := change.Header{Format: 1, Project: change.ProjectID{9}}
	c, err := change.New(hdr, []byte("membership payload"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsProject() {
		t.Error("Change with zero Config id should be a Project Change")
	}
}

func TestProjectChangeHasNoEpoch(t *testing.T) {
	hdr := change.Header{Format: 1, Project: change.ProjectID{9}, Epoch: 1}
	if _, err := change.New(hdr, nil, newKey(t)); err == nil {
		t.Error("Project Change with an epoch was accepted")
	}
}

func TestDecodeRejectsTruncatedEnvelope(t *testing.T) {
	c, err := change.New(configHeader(), []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	b := c.Bytes()
	for n := 0; n < len(b); n++ {
		if _, err := change.Decode(b[:n]); err == nil {
			t.Fatalf("envelope truncated to %d bytes was accepted", n)
		}
	}
	if _, err := change.Decode(append(bytes.Clone(b), 0)); err == nil {
		t.Error("envelope with trailing byte was accepted")
	}
}

func TestUnknownNonCriticalExtensionIsIgnored(t *testing.T) {
	hdr := configHeader()
	hdr.Extensions = []change.Extension{{Type: 0x7001, Value: []byte("from the future")}}
	c, err := change.New(hdr, []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Readable() {
		t.Error("unknown non-critical extension made the Change unreadable")
	}
	ext := got.Header().Extensions
	if len(ext) != 1 || ext[0].Type != 0x7001 || ext[0].Critical || string(ext[0].Value) != "from the future" {
		t.Errorf("extensions = %+v", ext)
	}
}

func TestUnknownCriticalExtensionMakesChangeUnreadable(t *testing.T) {
	hdr := configHeader()
	hdr.Extensions = []change.Extension{
		{Type: 0x7001, Value: []byte("ignorable")},
		{Type: 0x7002, Critical: true, Value: []byte("must understand")},
	}
	c, err := change.New(hdr, []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	// Still authentic: an old kith keeps and replicates it.
	got, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Readable() {
		t.Error("unknown critical extension should make the Change unreadable")
	}
}

func TestFormatAboveMaxIsUnreadableButAuthentic(t *testing.T) {
	hdr := configHeader()
	hdr.Format = change.MaxFormat + 1
	c, err := change.New(hdr, []byte("body"), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Readable() {
		t.Error("Change in a newer format should be unreadable")
	}
}

func TestDuplicateParentsCollapse(t *testing.T) {
	hdr := configHeader()
	hdr.Parents = []change.Hash{{0xaa}, {0xaa}}
	c, err := change.New(hdr, nil, newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Header().Parents; len(p) != 1 {
		t.Errorf("parents = %x, want one", p)
	}
}

func TestNewSealedSealsOverTheExactHeaderBytes(t *testing.T) {
	key := newKey(t)
	var seen []byte
	c, err := change.NewSealed(configHeader(), key, func(header []byte) ([]byte, error) {
		seen = bytes.Clone(header)
		return []byte("sealed"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(seen, c.HeaderBytes()) {
		t.Errorf("seal saw %x, want the signed header %x", seen, c.HeaderBytes())
	}
	if string(c.Body()) != "sealed" {
		t.Errorf("Body = %q, want the sealed bytes", c.Body())
	}
}
