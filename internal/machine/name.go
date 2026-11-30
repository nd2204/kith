package machine

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// NamePattern is the shape of a Machine name (PRD 10.8).
const NamePattern = "[a-z0-9][a-z0-9-]*"

var nameRE = regexp.MustCompile("^" + NamePattern + "$")

// ValidateName reports whether name can be a Machine name.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid machine name %q: must match %s", name, NamePattern)
	}
	return nil
}

// fallbackName is the Machine name when the hostname yields no usable letters.
const fallbackName = "machine"

// Slugify turns a hostname into a Machine name: the part before the first
// dot, lowercased, accents and apostrophes dropped, other runs of
// non-alphanumerics collapsed to one hyphen. "Alice's MacBook" becomes
// "alices-macbook". An IP address is not a name, so it yields "machine".
func Slugify(hostname string) string {
	if net.ParseIP(hostname) != nil {
		return fallbackName
	}
	if i := strings.IndexByte(hostname, '.'); i >= 0 {
		hostname = hostname[:i]
	}
	folded, _, err := transform.String(foldAccents(), hostname)
	if err != nil {
		folded = hostname
	}

	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(folded) {
		switch {
		case r == '\'' || r == '’':
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	if b.Len() == 0 {
		return fallbackName
	}
	return b.String()
}

// foldAccents strips combining marks ("ư" to "u") and maps the letters that
// do not decompose, such as Vietnamese "đ". A chain holds state, so each call
// gets its own.
func foldAccents() transform.Transformer {
	return transform.Chain(
		norm.NFD,
		runes.Remove(runes.In(unicode.Mn)),
		runes.Map(func(r rune) rune {
			switch r {
			case 'đ':
				return 'd'
			case 'Đ':
				return 'D'
			}
			return r
		}),
	)
}
