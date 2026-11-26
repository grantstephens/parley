package listcore

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
	"testing"
)

var block = SanitizeOptions{RemoteImages: RemoteImagesBlock}

func TestSanitizeKeepsBasicFormatting(t *testing.T) {
	out := Sanitize(`<p><b>b</b> <i>i</i> <a href="https://x.example">link</a></p><ul><li>one</li></ul><blockquote>q</blockquote>a<br>b`, block)
	for _, want := range []string{"<b>b</b>", "<i>i</i>", `href="https://x.example"`, "<ul>", "<li>one</li>", "<blockquote>q</blockquote>", "<br", "<p>"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if !strings.Contains(out, `rel="noopener noreferrer nofollow"`) {
		t.Errorf("link missing rel: %s", out)
	}
}

func TestSanitizeStripsDangerous(t *testing.T) {
	out := Sanitize(`<script>alert(1)</script><style>p{}</style><form action="/x"><input></form><iframe src="https://e.example"></iframe>`+
		`<p onclick="x()" style="color:red">hi</p><a href="javascript:alert(1)">j</a>`, block)
	for _, bad := range []string{"<script", "alert(1)", "<style", "p{}", "<form", "<iframe", "onclick", "style=", "javascript:"} {
		if strings.Contains(out, bad) {
			t.Errorf("found %q in %s", bad, out)
		}
	}
	if !strings.Contains(out, "hi") {
		t.Errorf("lost text: %s", out)
	}
}

func TestSanitizeImages(t *testing.T) {
	cid := SanitizeOptions{RemoteImages: RemoteImagesBlock, InlineCIDs: map[string]bool{"logo": true}}
	allow := SanitizeOptions{RemoteImages: RemoteImagesAllow, InlineCIDs: map[string]bool{"logo": true}}
	for _, c := range []struct {
		name, in string
		o        SanitizeOptions
		keep     bool
	}{
		{"cid known", `<img src="cid:logo">`, cid, true},
		{"cid unknown", `<img src="cid:other">`, cid, false},
		{"https block", `<img src="https://t.example/p.gif">`, cid, false},
		{"http block", `<img src="http://t.example/p.gif">`, cid, false},
		{"https allow", `<img src="https://t.example/p.gif">`, allow, true},
		{"http allow", `<img src="http://t.example/p.gif">`, allow, true},
		{"data block", `<img src="data:image/png;base64,AAAA">`, cid, false},
		{"data allow", `<img src="data:image/png;base64,AAAA">`, allow, false},
		{"no src", `<img alt="x">`, allow, false},
	} {
		out := Sanitize(c.in, c.o)
		if has := strings.Contains(out, "<img"); has != c.keep {
			t.Errorf("%s: kept=%v want %v: %s", c.name, has, c.keep, out)
		}
	}
}

func readLogo(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../testdata/mailgun/logo.png")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSafeInline(t *testing.T) {
	if !SafeInline(Attachment{ContentType: "image/png", Data: readLogo(t)}) {
		t.Error("real png should pass")
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if SafeInline(Attachment{ContentType: "image/png", Data: svg}) {
		t.Error("svg declared as png must fail")
	}
	if SafeInline(Attachment{ContentType: "image/svg+xml", Data: svg}) {
		t.Error("svg must fail")
	}
	if SafeInline(Attachment{ContentType: "image/png", Data: []byte("just some text, not an image")}) {
		t.Error("text declared png must fail")
	}
	webp := append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), make([]byte, 32)...)
	if SafeInline(Attachment{ContentType: "image/webp", Data: webp}) {
		t.Error("webp must fail")
	}
}

func TestStripImageMetadataRemovesExif(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := 0; x < 8; x++ {
		img.Set(x, x, color.RGBA{255, 0, 0, 255})
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	payload := append([]byte("Exif\x00\x00"), []byte("GPSLatitude 51.5 GPSLongitude -0.12")...)
	seg := append([]byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}, payload...)
	dirty := append(append(append([]byte{}, raw[:2]...), seg...), raw[2:]...)
	if !bytes.Contains(dirty, []byte("Exif")) {
		t.Fatal("test setup: no exif")
	}
	out, err := StripImageMetadata(Attachment{Filename: "p.jpg", ContentType: "image/jpeg", ContentID: "c1", Data: dirty})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Data, []byte("Exif")) || bytes.Contains(out.Data, []byte("GPS")) {
		t.Error("metadata survived")
	}
	if _, _, err := image.Decode(bytes.NewReader(out.Data)); err != nil {
		t.Errorf("output not a valid image: %v", err)
	}
	if out.Filename != "p.jpg" || out.ContentID != "c1" {
		t.Errorf("fields lost: %+v", out)
	}
	png, err := StripImageMetadata(Attachment{ContentType: "image/png", Data: readLogo(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, f, err := image.Decode(bytes.NewReader(png.Data)); err != nil || f != "png" {
		t.Errorf("png round trip: %v %s", err, f)
	}
	if _, err := StripImageMetadata(Attachment{Data: []byte("nope")}); err == nil {
		t.Error("garbage should error")
	}
}

func TestPlainFromHTML(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"paragraphs", `<p>one</p><p>two</p>`, "one\n\ntwo"},
		{"br", `a<br>b`, "a\nb"},
		{"list", `<ul><li>x</li><li>y</li></ul>`, "- x\n- y"},
		{"link", `<a href="https://x.example">site</a>`, "site <https://x.example>"},
		{"quote", `<blockquote>l1<br>l2</blockquote>`, "> l1\n> l2"},
		{"entities", `<p>fish &amp; chips &lt;3</p>`, "fish & chips <3"},
		{"script", `<p>a</p><script>x()</script>`, "a"},
	} {
		if got := PlainFromHTML(c.in); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestStripImageMetadataRefusesHugeDimensions(t *testing.T) {
	var ihdr bytes.Buffer
	binary.Write(&ihdr, binary.BigEndian, uint32(5000))
	binary.Write(&ihdr, binary.BigEndian, uint32(5000))
	ihdr.Write([]byte{8, 2, 0, 0, 0})
	var png bytes.Buffer
	png.Write([]byte("\x89PNG\r\n\x1a\n"))
	binary.Write(&png, binary.BigEndian, uint32(13))
	chunk := append([]byte("IHDR"), ihdr.Bytes()...)
	png.Write(chunk)
	binary.Write(&png, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	_, err := StripImageMetadata(Attachment{Data: png.Bytes()})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("err = %v", err)
	}
}
