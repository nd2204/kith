// Package kvfile reads and writes a Config's keys as a file other tools
// understand, in one of two formats:
//
//   - env: one `KEY="value"` line per key, sorted by key. Inside the double
//     quotes `\` and `"` are escaped with a backslash, and a newline or
//     carriage return is written as `\n` or `\r`, so every key takes one
//     line. `$` is written as is: tools that expand `${VAR}` in a dotenv
//     file should read the json format instead.
//   - json: a flat object whose values are always strings.
//
// `secrets download` and Mount write with it; `secrets upload` reads with
// it. Read takes what Write produces and the common dotenv forms people
// keep by hand: comments, `export`, unquoted and single-quoted values.
package kvfile

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Format is a file format for a Config's keys.
type Format string

const (
	Env  Format = "env"
	JSON Format = "json"
)

// ParseFormat checks a --format value.
func ParseFormat(s string) (Format, error) {
	switch f := Format(s); f {
	case Env, JSON:
		return f, nil
	}
	return "", fmt.Errorf("unknown format %q: use env or json", s)
}

// FormatOf guesses the format of a file from its name: json when it ends in
// .json, else env.
func FormatOf(path string) Format {
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		return JSON
	}
	return Env
}

// Write writes values to w in format f, keys sorted.
func Write(w io.Writer, f Format, values map[string]string) error {
	switch f {
	case Env:
		return writeEnv(w, values)
	case JSON:
		return writeJSON(w, values)
	}
	return fmt.Errorf("unknown format %q", f)
}

// Read parses a file in format f. It fails, naming the line, on anything
// it cannot read for sure, including a key given twice.
func Read(r io.Reader, f Format) (map[string]string, error) {
	switch f {
	case Env:
		return readEnv(r)
	case JSON:
		return readJSON(r)
	}
	return nil, fmt.Errorf("unknown format %q", f)
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

var envEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)

func writeEnv(w io.Writer, values map[string]string) error {
	bw := bufio.NewWriter(w)
	for _, k := range sortedKeys(values) {
		fmt.Fprintf(bw, "%s=\"%s\"\n", k, envEscaper.Replace(values[k]))
	}
	return bw.Flush()
}

func writeJSON(w io.Writer, values map[string]string) error {
	if values == nil {
		values = map[string]string{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(values)
}

// envParser reads an env file a rune at a time, tracking the line.
type envParser struct {
	s    string
	i    int
	line int
}

func readEnv(r io.Reader) (map[string]string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	p := envParser{s: string(b), line: 1}
	out := map[string]string{}
	seen := map[string]int{}
	for !p.done() {
		start := p.line
		key, value, ok, err := p.entry()
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", start, err)
		}
		if !ok {
			continue
		}
		if first, dup := seen[key]; dup {
			return nil, fmt.Errorf("line %d: %s is already set on line %d", start, key, first)
		}
		seen[key] = start
		out[key] = value
	}
	return out, nil
}

func (p *envParser) done() bool { return p.i >= len(p.s) }

func (p *envParser) peek() byte {
	if p.done() {
		return 0
	}
	return p.s[p.i]
}

func (p *envParser) next() byte {
	c := p.s[p.i]
	p.i++
	if c == '\n' {
		p.line++
	}
	return c
}

func (p *envParser) skipBlanks() {
	for !p.done() && (p.peek() == ' ' || p.peek() == '\t') {
		p.next()
	}
}

// endOfLine consumes the rest of the line, which may hold only blanks and a
// comment.
func (p *envParser) endOfLine() error {
	p.skipBlanks()
	if p.peek() == '#' {
		for !p.done() && p.peek() != '\n' {
			p.next()
		}
	}
	if p.peek() == '\r' {
		p.next()
	}
	if p.done() {
		return nil
	}
	if p.peek() != '\n' {
		return fmt.Errorf("unexpected %q after the value", p.restOfLine())
	}
	p.next()
	return nil
}

func (p *envParser) restOfLine() string {
	end := strings.IndexByte(p.s[p.i:], '\n')
	if end < 0 {
		return p.s[p.i:]
	}
	return strings.TrimSuffix(p.s[p.i:p.i+end], "\r")
}

// entry reads one line, or one entry whose quoted value spans lines. ok is
// false for a blank or comment line.
func (p *envParser) entry() (key, value string, ok bool, err error) {
	p.skipBlanks()
	switch p.peek() {
	case '#', '\n', '\r', 0:
		return "", "", false, p.endOfLine()
	}
	line := p.restOfLine()
	eq := strings.IndexByte(line, '=')
	if eq < 0 {
		return "", "", false, fmt.Errorf("expected KEY=value, got %q", line)
	}
	key = strings.TrimSpace(line[:eq])
	if rest, cut := strings.CutPrefix(key, "export"); cut && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
		key = strings.TrimSpace(rest)
	}
	if key == "" {
		return "", "", false, fmt.Errorf("expected KEY=value, got %q", line)
	}
	p.i += eq + 1
	p.skipBlanks()
	switch p.peek() {
	case '"':
		value, err = p.doubleQuoted()
	case '\'':
		value, err = p.singleQuoted()
	default:
		value = p.unquoted()
	}
	if err != nil {
		return "", "", false, err
	}
	return key, value, true, p.endOfLine()
}

func (p *envParser) doubleQuoted() (string, error) {
	p.next()
	var b strings.Builder
	for !p.done() {
		c := p.next()
		switch c {
		case '"':
			return b.String(), nil
		case '\\':
			if p.done() {
				return "", errors.New("unterminated double-quoted value")
			}
			switch e := p.next(); e {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"', '\\':
				b.WriteByte(e)
			default:
				b.WriteByte('\\')
				b.WriteByte(e)
			}
		default:
			b.WriteByte(c)
		}
	}
	return "", errors.New("unterminated double-quoted value")
}

func (p *envParser) singleQuoted() (string, error) {
	p.next()
	end := strings.IndexByte(p.s[p.i:], '\'')
	if end < 0 {
		return "", errors.New("unterminated single-quoted value")
	}
	v := p.s[p.i : p.i+end]
	for range end + 1 {
		p.next()
	}
	return v, nil
}

// unquoted reads to the end of the line. A `#` after a blank starts a
// comment; blanks around the value are dropped.
func (p *envParser) unquoted() string {
	line := p.restOfLine()
	v := line
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			v = v[:i]
			break
		}
	}
	p.i += len(line)
	return strings.TrimRight(v, " \t")
}

func readJSON(r io.Reader) (map[string]string, error) {
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("expected a JSON object of string values")
	}
	out := map[string]string{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key := t.(string)
		t, err = dec.Token()
		if err != nil {
			return nil, err
		}
		v, ok := t.(string)
		if !ok {
			if d, isDelim := t.(json.Delim); isDelim {
				return nil, fmt.Errorf("%s: value is a nested %s; only string values are allowed", key, map[json.Delim]string{'{': "object", '[': "array"}[d])
			}
			return nil, fmt.Errorf("%s: value %v is not a string; quote it", key, t)
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%s is set twice", key)
		}
		out[key] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON object")
	}
	return out, nil
}
