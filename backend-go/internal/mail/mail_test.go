package mail_test

// tests/test_mail.py and the mail half of tests/test_inbox_rules.py.

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/mail/mailtest"
)

func TestSummaryReadsHeadersAndStructureOnly(t *testing.T) {
	raw := mailtest.Build(mailtest.Mail{
		Subject: "Älplermagronen", MessageID: "<x@y>",
		Images: []mailtest.File{{Name: "a.png", Data: mailtest.Default()}, {Name: "b.png", Data: mailtest.Default()}},
	})
	summary := mail.Summarize(raw)
	if summary.From != "papa@example.ch" || summary.Subject != "Älplermagronen" || summary.MessageID != "<x@y>" {
		t.Fatalf("%+v", summary)
	}
	if len(summary.Attachments) != 2 {
		t.Fatalf("%+v", summary.Attachments)
	}
	for i, want := range []string{"a.png", "b.png"} {
		a := summary.Attachments[i]
		if a.Index != i || a.Name != want || a.Type != "image/png" || a.Size <= 0 {
			t.Errorf("attachment %d: %+v", i, a)
		}
	}
}

func TestSummaryWithoutMessageIDUsesAHash(t *testing.T) {
	if id := mail.Summarize(mailtest.Build(mailtest.Mail{})).MessageID; !strings.HasPrefix(id, "sha256:") {
		t.Fatal(id)
	}
}

func TestSummarySurvivesGarbage(t *testing.T) {
	summary := mail.Summarize([]byte("\xff\xfe not a mail at all"))
	if summary.From != "" || len(summary.Attachments) != 0 {
		t.Fatalf("%+v", summary)
	}
}

func from(header string) string {
	raw := "From: " + header + "\r\nTo: rezepte@example.ch\r\nSubject: x\r\nMessage-ID: <m@x>\r\n\r\nText\r\n"
	return mail.Summarize([]byte(raw)).From
}

// The email worker checks DMARC for the domain it reads from the raw From header; a header the backend reads
// differently (a comment, an address in an encoded-word) would file the mail under someone else's address.
func TestTheSenderIsTheOneTheWorkerChecked(t *testing.T) {
	for _, h := range []string{
		"victim@family.ch (<attacker@evil.com>)",
		"=?utf-8?q?victim=40family=2Ech?= (<attacker@evil.com>)",
	} {
		if got := from(h); got != "" {
			t.Errorf("%q: %q, want none", h, got)
		}
	}
}

func TestOrdinarySendersAreRead(t *testing.T) {
	for header, want := range map[string]string{
		"Papa <papa@example.ch>": "papa@example.ch",
		"papa@example.ch":        "papa@example.ch",
		// A name with umlauts comes as an encoded-word
		"=?utf-8?q?M=C3=BCller?= <mueller@example.ch>": "mueller@example.ch",
	} {
		if got := from(header); got != want {
			t.Errorf("%q: %q, want %q", header, got, want)
		}
	}
}

func TestTheSenderIsCasefoldedAsTheHubDoes(t *testing.T) {
	if got := from("Papa <Papa@Example.CH>"); got != "papa@example.ch" {
		t.Fatal(got)
	}
}

func TestBuiltMailReadsLikeAMail(t *testing.T) {
	raw := mail.Build("Scan 07.11.2026 10:00", "scan.invalid", "", time.Now(),
		[]mail.File{{Data: mailtest.Default(), Type: "image/png", Name: "scan-1.png"}})
	summary := mail.Summarize(raw)
	if summary.Subject != "Scan 07.11.2026 10:00" || !strings.HasSuffix(summary.MessageID, "@scan.invalid>") {
		t.Fatalf("%+v", summary)
	}
	if len(summary.Attachments) != 1 || summary.Attachments[0].Type != "image/png" {
		t.Fatalf("%+v", summary.Attachments)
	}
	text := mail.Build("Risotto", "text.invalid", "Risotto\n300 g Reis", time.Now(), nil)
	if !strings.Contains(mail.Read(text).Text, "300 g Reis") || len(mail.Summarize(text).Attachments) != 0 {
		t.Fatal("a built text mail")
	}
}

func TestReadsTextLinksAndImages(t *testing.T) {
	raw := mailtest.Build(mailtest.Mail{
		Text: mailtest.Text("Rezept https://a.example/r. und (https://b.example/x)"), HTML: `<p>Hallo <a href="https://c.example/y">Link</a></p><script>x</script>`,
		Images: []mailtest.File{{Name: "1.png", Data: mailtest.Default()}},
		Files:  []mailtest.File{{Name: "r.pdf", Data: []byte("%PDF-1"), Type: "application/pdf"}},
	})
	d := mail.Read(raw)
	if !strings.HasPrefix(d.Text, "Rezept") {
		t.Errorf("text %q", d.Text)
	}
	want := []string{"https://a.example/r", "https://b.example/x", "https://c.example/y"}
	if strings.Join(d.Links, " ") != strings.Join(want, " ") {
		t.Errorf("links %q", d.Links)
	}
	if len(d.Images) != 1 || d.Images[0].Index != 0 || len(d.Images[0].Data) == 0 {
		t.Errorf("images %v", d.Images)
	}
	if kind, data, ok := mail.Attachment(raw, 1); !ok || kind != "application/pdf" || string(data) != "%PDF-1" {
		t.Errorf("attachment 1: %q %q %v", kind, data, ok)
	}
	if _, _, ok := mail.Attachment(raw, 2); ok {
		t.Error("an attachment that is none")
	}
}

func TestHTMLOnlyMailIsReadAsText(t *testing.T) {
	raw := "Content-Type: text/html; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<div>Sch=F6n</div><div>Reis</div>"
	if got := mail.Read([]byte(raw)).Text; got != "Schön\nReis" {
		t.Fatalf("%q", got)
	}
}

// A hostile mail of the size the route accepts (25 MiB) is read in about a second: nothing in the reader is quadratic in
// the input (folded header lines, parameter continuations).
func hostile(t *testing.T, name string, raw []byte) {
	t.Helper()
	started := time.Now()
	summary := mail.Summarize(raw)
	mail.Read(raw)
	took := time.Since(started)
	t.Logf("%s: %d bytes in %v", name, len(raw), took)
	if took > 10*time.Second {
		t.Errorf("%s: %d bytes took %v", name, len(raw), took)
	}
	_ = summary
}

func TestAHostileFoldedTopLevelHeaderIsReadQuickly(t *testing.T) {
	raw := "From: Papa <papa@example.ch>\nSubject: a\n" + strings.Repeat(" "+strings.Repeat("b", 62)+"\n", 400_000) + "\nText\n"
	hostile(t, "folded top-level header", []byte(raw))
	if got := mail.Summarize([]byte("Subject: a\n b\n  c\n\nx")).Subject; got != "a b  c" {
		t.Errorf("a folded subject: %q", got)
	}
}

func TestAHostileFoldedPartHeaderIsReadQuickly(t *testing.T) {
	raw := "Subject: x\nContent-Type: multipart/mixed; boundary=B\n\n--B\nContent-Disposition: attachment;\n" +
		strings.Repeat(" filename=a;"+strings.Repeat(" ", 40)+"\n", 500_000) + "\nbody\n--B--\n"
	hostile(t, "folded part header", []byte(raw))
}

func TestHostileParameterContinuationsAreReadQuickly(t *testing.T) {
	var b strings.Builder
	b.WriteString("Subject: x\nContent-Type: multipart/mixed; boundary=B\n\n--B\nContent-Disposition: attachment; ")
	for n := range 1_000_000 {
		b.WriteString("filename*" + strconv.Itoa(n) + "=a; ")
	}
	b.WriteString("\n\nbody\n--B--\n")
	raw := []byte(b.String())
	hostile(t, "parameter continuations", raw)
	small := "Content-Type: multipart/mixed; boundary=B\n\n--B\nContent-Disposition: attachment; filename*0=\"foto \"; filename*1*=%C3%A4.png\n\nx\n--B--\n"
	if got := mail.Summarize([]byte(small)).Attachments[0].Name; got != "foto \u00e4.png" {
		t.Errorf("continued filename: %q", got)
	}
}

func TestHostileManyPartsAndHeadersAreReadQuickly(t *testing.T) {
	var b strings.Builder
	b.WriteString("Subject: x\nContent-Type: multipart/mixed; boundary=B\n\n")
	for range 400_000 {
		b.WriteString("--B\nContent-Disposition: attachment; filename=a.png\nX: y\n\nz\n")
	}
	b.WriteString("--B--\n")
	hostile(t, "many parts", []byte(b.String()))
	var links strings.Builder
	for n := range 200_000 {
		links.WriteString("https://a.example/" + strconv.Itoa(n) + " ")
	}
	hostile(t, "many links", []byte("Subject: x\n\n"+links.String()))
}
