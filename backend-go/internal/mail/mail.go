// Package mail reads the recipe mails (mail.py). On arrival only the headers and the MIME structure are read (Summarize);
// the content is decoded only when a parent processes the mail (Read).
package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// AttachmentInfo is what is known of an attachment without decoding it (the stored JSON's keys in Python's order).
type AttachmentInfo struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Size  int    `json:"size"`
}

// Summary is a mail's sender, subject, date and attachments.
type Summary struct {
	// From is the sender's address (casefolded), "" for none or more than one
	From        string
	Subject     string
	SentAt      *time.Time
	MessageID   string
	Attachments []AttachmentInfo
}

// Clean is a text a database can store: what isn't UTF-8 becomes "?", stripped and cut to limit characters.
func Clean(text string, limit int) string {
	var sb strings.Builder
	for _, r := range text {
		if r == utf8.RuneError {
			r = '?'
		}
		sb.WriteRune(r)
	}
	return pytext.Cut(pytext.Strip(sb.String()), limit)
}

func headerText(p *part, name string) string {
	v, ok := p.get(name)
	if !ok {
		return ""
	}
	return Clean(decodeHeader(v), 300)
}

// How the email worker (cloudflare/email-worker, fromDomain) reads the sender's domain from the From header for its DMARC
// check: the address in <...>, else the first thing that looks like one
var (
	workerAngle = regexp.MustCompile(`<([^<>\s]+@[^<>\s]+)>`)
	workerBare  = regexp.MustCompile(`[^\s<>,"]+@[^\s<>,"]+`)
)

// rawFrom is the first From header as it came (not decoded), its folded lines joined.
func rawFrom(raw []byte) string {
	head := string(raw)
	if i := strings.Index(head, "\r\n\r\n"); i >= 0 {
		head = head[:i]
	}
	if i := strings.Index(head, "\n\n"); i >= 0 {
		head = head[:i]
	}
	head = replaceInvalid(head)
	for _, field := range strings.Split(strings.NewReplacer("\r\n", "\n").Replace(unfold(head)), "\n") {
		if len(field) >= 5 && strings.EqualFold(field[:5], "from:") {
			return field[5:]
		}
	}
	return ""
}

// unfold joins folded lines: a line break (with its CR) followed by blanks becomes one space. One pass, no regexp.
func unfold(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); {
		j := i
		if s[j] == '\r' {
			j++
		}
		if j < len(s) && s[j] == '\n' {
			k := j + 1
			for k < len(s) && (s[k] == ' ' || s[k] == '\t') {
				k++
			}
			if k > j+1 {
				sb.WriteByte(' ')
				i = k
				continue
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func domainOf(address string) string {
	parts := strings.Split(address, "@")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

func workerDomain(raw []byte) (string, bool) {
	header := rawFrom(raw)
	address := ""
	if m := workerAngle.FindStringSubmatch(header); m != nil {
		address = m[1]
	} else if m := workerBare.FindString(header); m != "" {
		address = m
	} else {
		return "", false
	}
	return pytext.Casefold(domainOf(address)), true
}

func hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Summarize is summarize: sender, subject, date and the attachments' names, types and sizes; no part is decoded.
func Summarize(raw []byte) Summary {
	root := parse(raw, 0)
	summary := Summary{Subject: "?", MessageID: hash(raw), Attachments: []AttachmentInfo{}}
	var senders []string
	for _, h := range root.headers {
		if strings.EqualFold(h.name, "From") {
			for _, a := range addresses(decodeHeader(h.value)) {
				if a = pytext.Casefold(a); strings.Contains(a, "@") {
					senders = append(senders, a)
				}
			}
		}
	}
	// The sender is only someone if the worker checked that same domain (DMARC): a header read two ways (a comment, an
	// address inside an encoded-word) is nobody's
	if len(senders) == 1 {
		if domain, ok := workerDomain(raw); !ok || domainOf(senders[0]) != domain {
			senders = nil
		}
	}
	if len(senders) == 1 {
		summary.From = senders[0]
	}
	if v, ok := root.get("Date"); ok {
		if t, err := mail.ParseDate(decodeHeader(v)); err == nil {
			t = t.UTC()
			summary.SentAt = &t
		}
	}
	for index, p := range attachmentParts(root) {
		summary.Attachments = append(summary.Attachments, AttachmentInfo{
			Index: index, Name: Clean(p.filename(), 200), Type: p.kind,
			// The encoded payload's length: close enough, and nothing is decoded
			Size: len(p.body),
		})
	}
	if id := headerText(root, "Message-ID"); id != "" {
		summary.MessageID = id
	}
	if s := headerText(root, "Subject"); s != "" {
		summary.Subject = s
	}
	return summary
}

// Attachment is attachment: one attachment's type and bytes (decoded only when someone asks for it); false for an index
// that is none.
func Attachment(raw []byte, index int) (kind string, data []byte, ok bool) {
	parts := attachmentParts(parse(raw, 0))
	if index < 0 || index >= len(parts) {
		return "", nil, false
	}
	return parts[index].kind, parts[index].payload(), true
}

// Image is an image attachment: its index among the attachments, and its bytes.
type Image struct {
	Index int
	Data  []byte
}

// Decoded is a whole mail, decoded.
type Decoded struct {
	Text   string
	Links  []string
	Images []Image
}

// addresses are the address specs of an address header (decoded): comments dropped, "Name <addr>" and bare addresses.
func addresses(value string) []string {
	var cleaned strings.Builder
	depth, quoted := 0, false
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case quoted:
			cleaned.WriteByte(c)
			if c == '\\' && i+1 < len(value) {
				i++
				cleaned.WriteByte(value[i])
			} else if c == '"' {
				quoted = false
			}
		case depth > 0:
			if c == '\\' {
				i++
			} else if c == '(' {
				depth++
			} else if c == ')' {
				depth--
			}
		case c == '(':
			depth++
		case c == '"':
			quoted = true
			cleaned.WriteByte(c)
		default:
			cleaned.WriteByte(c)
		}
	}
	var out []string
	for _, segment := range splitAddresses(cleaned.String()) {
		if open := strings.LastIndex(segment, "<"); open >= 0 {
			if shut := strings.Index(segment[open:], ">"); shut > 0 {
				addr := strings.TrimSpace(segment[open+1 : open+shut])
				if colon := strings.LastIndex(addr, ":"); colon >= 0 {
					addr = addr[colon+1:]
				}
				out = append(out, addr)
				continue
			}
		}
		if _, after, ok := strings.Cut(segment, ":"); ok && !strings.Contains(segment[:strings.Index(segment, ":")], "@") {
			segment = after
		}
		out = append(out, strings.Trim(strings.TrimSpace(segment), ";"))
	}
	return out
}

// splitAddresses splits at commas outside quotes and angle brackets.
func splitAddresses(s string) []string {
	var out []string
	start, quoted, angle := 0, false, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case c == '<' && !quoted:
			angle = true
		case c == '>' && !quoted:
			angle = false
		case c == ',' && !quoted && !angle:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// textTags are the elements that start a new line in an HTML mail's text.
var textTags = map[string]bool{"br": true, "p": true, "div": true, "li": true, "tr": true, "h1": true, "h2": true, "h3": true}

// HTMLText is html_text: the visible text of an HTML page and its link targets (http and https only).
func HTMLText(page string) (string, []string) {
	var parts, links []string
	skip := 0
	z := xhtml.NewTokenizer(strings.NewReader(page))
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			lines := []string{}
			for _, line := range SplitLines(strings.Join(parts, "")) {
				if joined := strings.Join(pytext.Split(line), " "); joined != "" {
					lines = append(lines, joined)
				}
			}
			return strings.Join(lines, "\n"), links
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			href := ""
			for hasAttr {
				var key, value []byte
				key, value, hasAttr = z.TagAttr()
				if string(key) == "href" {
					href = string(value)
				}
			}
			if tag == "script" || tag == "style" {
				skip++
			}
			if tag == "a" {
				if l := strings.ToLower(href); strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
					links = append(links, href)
				}
			}
			if textTags[tag] {
				parts = append(parts, "\n")
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			if tag := string(name); (tag == "script" || tag == "style") && skip > 0 {
				skip--
			}
		case xhtml.TextToken:
			if skip == 0 {
				parts = append(parts, string(z.Text()))
			}
		}
	}
}

// SplitLines is str.splitlines: at \n, \r, \r\n and the other line boundaries Python knows.
func SplitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
			out = append(out, s[start:i])
			start = i + size
		case '\r':
			out = append(out, s[start:i])
			start = i + 1
			if strings.HasPrefix(s[start:], "\n") {
				start++
				i++
			}
		}
		i += size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

var link = regexp.MustCompile("(?i)https?://[^\\s\\p{Z}\\x{85}\\x{1c}-\\x{1f}<>\"')\\]]+")

// Read is content: the whole mail, decoded: only when a parent processes it.
func Read(raw []byte) Decoded {
	root := parse(raw, 0)
	var plain, html string
	root.walk(func(p *part) {
		if p.isMultipart() || p.disposition() == "attachment" {
			return
		}
		switch p.kind {
		case "text/plain":
			if plain == "" {
				if t, err := p.text(); err == nil {
					plain = t
				}
			}
		case "text/html":
			if html == "" {
				if t, err := p.text(); err == nil {
					html = t
				}
			}
		}
	})
	var htmlBody string
	var htmlLinks []string
	if html != "" {
		htmlBody, htmlLinks = HTMLText(html)
	}
	text := plain
	if text == "" {
		text = htmlBody
	}
	links := []string{}
	seen := map[string]bool{}
	for _, l := range append(link.FindAllString(text, -1), htmlLinks...) {
		if l = strings.TrimRight(l, ".,;:!?"); !seen[l] {
			seen[l] = true
			links = append(links, l)
		}
	}
	d := Decoded{Text: pytext.Strip(text), Links: links}
	for index, p := range attachmentParts(root) {
		if strings.HasPrefix(p.kind, "image/") {
			d.Images = append(d.Images, Image{index, p.payload()})
		}
	}
	return d
}
