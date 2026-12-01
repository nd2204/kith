package update

import (
	"strconv"
	"strings"
)

// Newer reports whether release a comes after release b. Both are tags
// such as v1.2.3 or v1.2.3-rc.4; a release candidate comes before its
// release. Anything else, such as "dev", is newer than nothing and older
// than nothing: false.
func Newer(a, b string) bool {
	va, ok := parse(a)
	if !ok {
		return false
	}
	vb, ok := parse(b)
	if !ok {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

// parse reads vX.Y.Z[-rc.N] as {X, Y, Z, N}, where a release without -rc
// has N past every candidate.
func parse(tag string) ([4]int, bool) {
	var v [4]int
	rest, ok := strings.CutPrefix(tag, "v")
	if !ok {
		return v, false
	}
	core, rc, hasRC := strings.Cut(rest, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || (len(p) > 1 && p[0] == '0') {
			return v, false
		}
		v[i] = n
	}
	v[3] = int(^uint(0) >> 1)
	if hasRC {
		n, ok := strings.CutPrefix(rc, "rc.")
		if !ok {
			return v, false
		}
		k, err := strconv.Atoi(n)
		if err != nil || k < 0 {
			return v, false
		}
		v[3] = k
	}
	return v, true
}
