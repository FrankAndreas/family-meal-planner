package mail

// A small MIME reader that reads what Python's email package reads, as leniently: headers (folded, with encoded words),
// the parts of a multipart, the transfer encodings and the text charsets. Nothing is decoded until it is asked for.

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
)

// maxDepth is how deep parts nest: a mail of thousands of nested parts is read as far as this and no further.
const maxDepth = 50

type header struct{ name, value string }

type params map[string]string

// part is one MIME entity: its headers, its raw body (still encoded), and its children (a multipart's parts, or the
// message inside a message/rfc822).
type part struct {
	headers  []header
	body     []byte
	children []*part
	// kind is the lower-case content type, params its parameters
	kind   string
	params params
}

func (p *part) get(name string) (string, bool) {
	for _, h := range p.headers {
		if strings.EqualFold(h.name, name) {
			return h.value, true
		}
	}
	return "", false
}

func (p *part) isMultipart() bool { return p.children != nil }

// parse reads a message or a part.
func parse(raw []byte, depth int) *part {
	p := &part{}
	rest := raw
	// Folded lines are collected and joined once: a header of many short lines costs no more than one long line
	var folded []string
	finish := func() {
		if len(folded) > 0 {
			p.headers[len(p.headers)-1].value += strings.Join(folded, "")
			folded = folded[:0]
		}
	}
	for len(rest) > 0 {
		line, after := nextLine(rest)
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) == 0 {
			rest = after
			break
		}
		if (trimmed[0] == ' ' || trimmed[0] == '\t') && len(p.headers) > 0 {
			folded = append(folded, string(trimmed))
			rest = after
			continue
		}
		colon := bytes.IndexByte(trimmed, ':')
		if colon <= 0 || bytes.ContainsAny(trimmed[:colon], " \t") {
			// Not a header: the body starts here
			break
		}
		finish()
		p.headers = append(p.headers, header{string(trimmed[:colon]), strings.TrimLeft(string(trimmed[colon+1:]), " \t")})
		rest = after
	}
	finish()
	p.body = rest
	p.kind, p.params = "text/plain", params{}
	if v, ok := p.get("Content-Type"); ok {
		kind, ps := parseParams(v)
		kind = strings.ToLower(strings.TrimSpace(kind))
		if strings.Count(kind, "/") == 1 && !strings.HasPrefix(kind, "/") && !strings.HasSuffix(kind, "/") {
			p.kind, p.params = kind, ps
		}
	}
	if depth >= maxDepth {
		return p
	}
	switch {
	case strings.HasPrefix(p.kind, "multipart/"):
		if boundary := p.params["boundary"]; boundary != "" {
			p.children = split(p.body, boundary, depth)
		}
	case p.kind == "message/rfc822":
		p.children = []*part{parse(p.body, depth+1)}
	}
	return p
}

func nextLine(b []byte) (line, rest []byte) {
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return b, nil
	}
	return b[:i+1], b[i+1:]
}

// split cuts a multipart's body at its delimiter lines. The line ending before a delimiter belongs to it. Text after the
// closing delimiter is ignored; without one the last part runs to the end.
func split(body []byte, boundary string, depth int) []*part {
	open, shut := "--"+boundary, "--"+boundary+"--"
	children := []*part{}
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		chunk := body[start:end]
		// Drop the line ending that belongs to the delimiter
		chunk = bytes.TrimSuffix(bytes.TrimSuffix(chunk, []byte("\n")), []byte("\r"))
		children = append(children, parse(chunk, depth+1))
	}
	for offset := 0; offset < len(body); {
		line, _ := nextLine(body[offset:])
		next := offset + len(line)
		if !bytes.HasPrefix(line, []byte("--")) {
			offset = next
			continue
		}
		text := strings.TrimRight(string(line), " \t\r\n")
		switch text {
		case shut:
			flush(offset)
			return children
		case open:
			flush(offset)
			start = next
		}
		offset = next
	}
	flush(len(body))
	return children
}

// parseParams reads "value; k=v; k2="v 2"" into the value and its parameters (keys in lower case), with RFC 2231 values
// (name*=utf-8”%C3%A4, name*0=..., name*1=...) put together.
func parseParams(s string) (string, params) {
	fields := splitQuoted(s, ';')
	out := params{}
	// pieces of a value split over parameters (name*0, name*1*, ...), by name and index
	type piece struct {
		value    string
		extended bool
	}
	continued := map[string]map[int]piece{}
	var order []string
	for _, f := range fields[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), unquote(strings.TrimSpace(v))
		name, rest, star := strings.Cut(k, "*")
		switch {
		case !star:
			out[k] = v
		case rest == "":
			out[name] = extended(v)
		default:
			index, isExtended := strings.CutSuffix(rest, "*")
			n, err := strconv.Atoi(index)
			if err != nil || n < 0 {
				continue
			}
			if continued[name] == nil {
				continued[name] = map[int]piece{}
				order = append(order, name)
			}
			continued[name][n] = piece{v, isExtended}
		}
	}
	for _, name := range order {
		var sb strings.Builder
		for n := 0; ; n++ {
			p, found := continued[name][n]
			if !found {
				break
			}
			if p.extended {
				sb.WriteString(extendedPart(p.value, n == 0))
			} else {
				sb.WriteString(p.value)
			}
		}
		if _, set := out[name]; !set {
			out[name] = sb.String()
		}
	}
	return strings.TrimSpace(fields[0]), out
}

// extended is an RFC 2231 value: charset'language'percent-encoded.
func extended(v string) string { return extendedPart(v, true) }

func extendedPart(v string, first bool) string {
	charset := "utf-8"
	if first {
		parts := strings.SplitN(v, "'", 3)
		if len(parts) == 3 {
			if parts[0] != "" {
				charset = parts[0]
			}
			v = parts[2]
		}
	}
	var raw []byte
	for i := 0; i < len(v); i++ {
		if v[i] == '%' && i+2 < len(v)+0 && isHex(v[i+1]) && isHex(v[i+2]) {
			raw = append(raw, hexVal(v[i+1])<<4|hexVal(v[i+2]))
			i += 2
			continue
		}
		raw = append(raw, v[i])
	}
	text, err := decodeCharset(raw, charset)
	if err != nil {
		return strings.ToValidUTF8(string(raw), "?")
	}
	return text
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// splitQuoted splits at sep outside quotes.
func splitQuoted(s string, sep byte) []string {
	var out []string
	start, quoted := 0, false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && quoted:
			i++
		case s[i] == '"':
			quoted = !quoted
		case s[i] == sep && !quoted:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
		var sb strings.Builder
		for i := 0; i < len(v); i++ {
			if v[i] == '\\' && i+1 < len(v) {
				i++
			}
			sb.WriteByte(v[i])
		}
		return sb.String()
	}
	return v
}

var decoder = &mime.WordDecoder{CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
	e, err := htmlindex.Get(charset)
	if err != nil {
		return nil, err
	}
	return e.NewDecoder().Reader(input), nil
}}

// decodeHeader is a header's text: unfolded already, encoded words decoded, bytes that are no UTF-8 as U+FFFD.
func decodeHeader(v string) string {
	if decoded, err := decoder.DecodeHeader(v); err == nil {
		v = decoded
	}
	return replaceInvalid(v)
}

// replaceInvalid turns every byte that is no UTF-8 into U+FFFD.
func replaceInvalid(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var sb strings.Builder
	for _, r := range s {
		sb.WriteRune(r)
	}
	return sb.String()
}

func (p *part) disposition() string {
	v, ok := p.get("Content-Disposition")
	if !ok {
		return ""
	}
	value, _ := parseParams(v)
	return strings.ToLower(value)
}

func (p *part) filename() string {
	if v, ok := p.get("Content-Disposition"); ok {
		if _, ps := parseParams(v); ps["filename"] != "" {
			return decodeHeader(ps["filename"])
		}
	}
	if n := p.params["name"]; n != "" {
		return decodeHeader(n)
	}
	return ""
}

// walk calls fn for the part and everything inside it, parents first.
func (p *part) walk(fn func(*part)) {
	fn(p)
	for _, c := range p.children {
		c.walk(fn)
	}
}

// attachmentParts are the parts that are attachments, in order: a file attached, or an inline one that has a name.
func attachmentParts(root *part) []*part {
	var out []*part
	root.walk(func(p *part) {
		if p.isMultipart() {
			return
		}
		d := p.disposition()
		if d != "attachment" && d != "inline" {
			return
		}
		if d == "inline" && p.filename() == "" {
			return
		}
		out = append(out, p)
	})
	return out
}

// payload is the part's body with its transfer encoding undone.
func (p *part) payload() []byte {
	enc, _ := p.get("Content-Transfer-Encoding")
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "base64":
		return decodeBase64(p.body)
	case "quoted-printable":
		return decodeQP(p.body)
	}
	return p.body
}

func decodeBase64(b []byte) []byte {
	clean := make([]byte, 0, len(b))
	for _, c := range b {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' {
			clean = append(clean, c)
		} else if c == '=' {
			break
		}
	}
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(clean)))
	n, _ := base64.RawStdEncoding.Decode(out, clean)
	return out[:n]
}

// decodeQP is quopri.decodestring: an "=" that starts no escape stays as it is.
func decodeQP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] != '=' {
			out = append(out, b[i])
			continue
		}
		switch {
		case i+1 < len(b) && b[i+1] == '\n':
			i++
		case i+2 < len(b) && b[i+1] == '\r' && b[i+2] == '\n':
			i += 2
		case i+2 < len(b) && isHex(b[i+1]) && isHex(b[i+2]):
			out = append(out, hexVal(b[i+1])<<4|hexVal(b[i+2]))
			i += 2
		case i+1 == len(b):
			// A soft break at the very end
		default:
			out = append(out, '=')
		}
	}
	return out
}

var errCharset = errors.New("unknown charset")

// decodeCharset reads bytes in a charset as Python's decode(charset, errors="replace") does.
func decodeCharset(b []byte, charset string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "us-ascii", "ascii", "ansi_x3.4-1968", "646":
		var sb strings.Builder
		for _, c := range b {
			if c < 0x80 {
				sb.WriteByte(c)
			} else {
				sb.WriteRune(utf8.RuneError)
			}
		}
		return sb.String(), nil
	case "utf-8", "utf8":
		return replaceInvalid(string(b)), nil
	case "iso-8859-1", "iso8859-1", "latin-1", "latin1", "l1", "iso_8859-1":
		text, err := charmap.ISO8859_1.NewDecoder().Bytes(b)
		return string(text), err
	}
	e, err := htmlindex.Get(charset)
	if err != nil {
		return "", errCharset
	}
	text, err := e.NewDecoder().Bytes(b)
	if err != nil {
		return "", err
	}
	return replaceInvalid(string(text)), nil
}

// text is a text part decoded (get_content); an unknown charset is an error.
func (p *part) text() (string, error) {
	charset := p.params["charset"]
	if charset == "" {
		charset = "us-ascii"
	}
	return decodeCharset(p.payload(), charset)
}
