// Package mailtest makes the invented mails the tests use (tests/mails.py): a mail as a phone sends it when sharing, with
// text, maybe HTML, and pictures attached. Nothing here is a real mail.
package mailtest

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime"
	"strings"
)

// File is an attachment.
type File struct {
	Name string
	Data []byte
	// Type is the MIME type; "" is image/png
	Type string
}

// Mail says what a mail has; the zero value is the mail of build_mail's defaults except that every field set here wins.
type Mail struct {
	From      string
	Subject   string
	Text      *string
	HTML      string
	Images    []File
	MessageID string
	Files     []File
	// Raw headers added as they are
	Extra []string
}

// PNG is a w x h picture of one colour (tests/mails.py: png).
func PNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// Default is the picture png() makes with no arguments.
func Default() []byte { return PNG(600, 400, color.RGBA{200, 80, 40, 255}) }

// Sized is a picture of the default colour in another size.
func Sized(w, h int) []byte { return PNG(w, h, color.RGBA{200, 80, 40, 255}) }

// Colored is a 600x400 picture of another colour.
func Colored(r, g, b uint8) []byte { return PNG(600, 400, color.RGBA{r, g, b, 255}) }

func s(v string) *string { return &v }

// Text is a pointer to v, for Mail.Text.
func Text(v string) *string { return s(v) }

// Build is build_mail.
func Build(m Mail) []byte {
	if m.From == "" {
		m.From = "papa@example.ch"
	}
	if m.Subject == "" {
		m.Subject = "Rezept"
	}
	text := "Schau mal"
	if m.Text != nil {
		text = *m.Text
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "From: Papa <%s>\nTo: rezepte@example.ch\nSubject: %s\nDate: Thu, 29 Oct 2026 20:15:00 +0100\n",
		m.From, mime.QEncoding.Encode("utf-8", m.Subject))
	if m.MessageID != "" {
		fmt.Fprintf(&out, "Message-ID: %s\n", m.MessageID)
	}
	for _, h := range m.Extra {
		out.WriteString(h + "\n")
	}
	out.WriteString("MIME-Version: 1.0\n")
	plain := "Content-Type: text/plain; charset=\"utf-8\"\nContent-Transfer-Encoding: 8bit\n\n" + text + "\n"
	body := plain
	if m.HTML != "" {
		body = "Content-Type: multipart/alternative; boundary=\"ALT\"\n\n--ALT\n" + plain +
			"\n--ALT\nContent-Type: text/html; charset=\"utf-8\"\nContent-Transfer-Encoding: 8bit\n\n" + m.HTML + "\n\n--ALT--\n"
	}
	files := []File{}
	for _, f := range m.Images {
		f.Type = "image/png"
		files = append(files, f)
	}
	files = append(files, m.Files...)
	if len(files) == 0 {
		out.WriteString(body)
		return out.Bytes()
	}
	out.WriteString("Content-Type: multipart/mixed; boundary=\"MIX\"\n\n--MIX\n" + body)
	for _, f := range files {
		kind := f.Type
		if kind == "" {
			kind = "image/png"
		}
		encoded := base64.StdEncoding.EncodeToString(f.Data)
		var lines []string
		for len(encoded) > 76 {
			lines, encoded = append(lines, encoded[:76]), encoded[76:]
		}
		lines = append(lines, encoded)
		fmt.Fprintf(&out, "\n--MIX\nContent-Type: %s\nContent-Transfer-Encoding: base64\nContent-Disposition: attachment; filename=\"%s\"\n\n%s\n",
			kind, f.Name, strings.Join(lines, "\n"))
	}
	out.WriteString("\n--MIX--\n")
	return out.Bytes()
}
