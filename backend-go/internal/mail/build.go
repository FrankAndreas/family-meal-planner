package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"strings"
	"time"
	"unicode/utf8"
)

// File is something attached to a mail made in the app.
type File struct {
	Data []byte
	// Type is the MIME type ("image/png"), Name the file name
	Type, Name string
}

// Build is build: a mail made in the app (a scan's photos, a pasted text), so it is stored, processed and shown like one
// that came in. domain makes its Message-ID tell where it came from.
func Build(subject, domain, text string, now time.Time, attachments []File) []byte {
	var out bytes.Buffer
	line := func(format string, args ...any) { fmt.Fprintf(&out, format+"\n", args...) }
	line("Subject: %s", encodeHeader(subject))
	line("Date: %s", now.UTC().Format("Mon, 02 Jan 2006 15:04:05 -0000"))
	line("Message-ID: %s", messageID(now, domain))
	line("MIME-Version: 1.0")
	body := textBody(text)
	if len(attachments) == 0 {
		body.write(&out)
		return out.Bytes()
	}
	boundary := "===============" + randomHex(8) + "=="
	line("Content-Type: multipart/mixed; boundary=%q", boundary)
	line("")
	fmt.Fprintf(&out, "--%s\n", boundary)
	body.write(&out)
	for _, f := range attachments {
		fmt.Fprintf(&out, "\n--%s\n", boundary)
		fmt.Fprintf(&out, "Content-Type: %s\nContent-Transfer-Encoding: base64\nContent-Disposition: attachment; filename=%q\n\n",
			cleanToken(f.Type), encodeParam(f.Name))
		wrap(&out, base64.StdEncoding.EncodeToString(f.Data))
	}
	fmt.Fprintf(&out, "\n--%s--\n", boundary)
	return out.Bytes()
}

type textPart struct {
	encoding string
	body     string
}

func (t textPart) write(out *bytes.Buffer) {
	fmt.Fprintf(out, "Content-Type: text/plain; charset=\"utf-8\"\nContent-Transfer-Encoding: %s\n\n%s", t.encoding, t.body)
}

// textBody is the text as set_content writes it: lines joined by \n, a last \n, 7bit if it is plain ASCII, 8bit as it is
// if its lines are short enough, else base64.
func textBody(text string) textPart {
	lines := bytesLines(text)
	if len(lines) == 0 {
		return textPart{"7bit", ""}
	}
	body := strings.Join(lines, "\n") + "\n"
	ascii, long := true, false
	for _, l := range lines {
		long = long || len(l) > 998
		for i := 0; i < len(l); i++ {
			ascii = ascii && l[i] < 0x80 && l[i] != 0
		}
		long = long || strings.ContainsRune(l, 0)
	}
	switch {
	case ascii && !long:
		return textPart{"7bit", body}
	case !long:
		return textPart{"8bit", body}
	}
	var sb strings.Builder
	wrap(&sb, base64.StdEncoding.EncodeToString([]byte(body)))
	return textPart{"base64", sb.String()}
}

// bytesLines is bytes.splitlines: only \n, \r and \r\n break a line.
func bytesLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			out = append(out, s[start:i])
			start = i + 1
		case '\r':
			out = append(out, s[start:i])
			start = i + 1
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
				start = i + 1
			}
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

type writer interface{ WriteString(string) (int, error) }

func wrap(out writer, encoded string) {
	for len(encoded) > 76 {
		out.WriteString(encoded[:76] + "\n")
		encoded = encoded[76:]
	}
	out.WriteString(encoded + "\n")
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// messageID is make_msgid(domain=domain): <timestamp.pid.random@domain>.
func messageID(now time.Time, domain string) string {
	var n [4]byte
	_, _ = rand.Read(n[:])
	return fmt.Sprintf("<%s.%d.%d@%s>", now.UTC().Format("20060102150405.000000"), 1, uint32(n[0])<<24|uint32(n[1])<<16|uint32(n[2])<<8|uint32(n[3]), domain)
}

func cleanToken(s string) string {
	return strings.Map(func(r rune) rune {
		if r <= ' ' || r == ';' || r >= 0x7f {
			return -1
		}
		return r
	}, s)
}

// plainHeader says whether text can be a header as it is.
func plainHeader(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

// encodeHeader is a header's value: as it is if it is printable ASCII, else as encoded words (a line break can't be in it).
func encodeHeader(s string) string {
	if plainHeader(s) {
		return s
	}
	s = strings.NewReplacer("\r", " ", "\n", " ").Replace(strings.ToValidUTF8(s, "?"))
	return mime.QEncoding.Encode("utf-8", s)
}

func encodeParam(s string) string {
	if plainHeader(s) && !strings.ContainsAny(s, `"\`) {
		return s
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "?")
	}
	return mime.QEncoding.Encode("utf-8", strings.NewReplacer("\r", " ", "\n", " ", `"`, "'", `\`, "/").Replace(s))
}
