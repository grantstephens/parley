package httpd

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"

	"github.com/HugoSmits86/nativewebp"
	"github.com/grantstephens/parley/listcore"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Uploaded brand images are stored in the form the web wants: SVG is kept as
// it is (vector, already ideal at any size), and every raster is resized to
// fit its slot and re-encoded as lossless WebP — flat graphics with few
// colours compress far better than PNG at the same crispness.

const (
	maxBrandBytes = 2 << 20 // the upload, before conversion
	// An SVG is text; a logo has no business being bigger than this.
	maxSVGBytes = 128 << 10
	// A decode bound: a small file can declare a huge canvas, and decoding
	// would allocate it all before any resize happens.
	maxBrandPixels = 25_000_000
	maxLogoDim     = 512
	maxFaviconDim  = 64
)

var (
	errBrandTooBig   = errors.New("brand image too large")
	errBrandUnusable = errors.New("brand image unreadable")
)

// brandAction says what a form post asks to do with one brand image.
type brandAction int

const (
	brandKeep brandAction = iota
	brandSet
	brandClear
)

// formBrand reads one brand upload: a chosen file becomes the stored form,
// the matching checkbox clears back to the built-in pennant, and a post with
// neither leaves the current value alone.
func formBrand(r *http.Request, field string, maxDim int) (listcore.BrandAsset, brandAction, error) {
	if r.PostFormValue(field+"_default") != "" {
		return listcore.BrandAsset{}, brandClear, nil
	}
	f, hdr, err := r.FormFile(field)
	if err != nil {
		return listcore.BrandAsset{}, brandKeep, nil // no file was chosen
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBrandBytes+1))
	if err != nil {
		return listcore.BrandAsset{}, brandKeep, err
	}
	if len(data) > maxBrandBytes {
		return listcore.BrandAsset{}, brandKeep, errBrandTooBig
	}
	a, err := convertBrand(hdr.Header.Get("Content-Type"), data, maxDim)
	if err != nil {
		return listcore.BrandAsset{}, brandKeep, err
	}
	return a, brandSet, nil
}

// convertBrand turns an uploaded image into the stored asset. ctype is what
// the form declared; the raster path re-decodes, so a lie about the type
// cannot smuggle anything past the decoder.
func convertBrand(ctype string, data []byte, maxDim int) (listcore.BrandAsset, error) {
	if len(data) == 0 {
		return listcore.BrandAsset{}, errBrandUnusable
	}
	// SVG by content, not just by the form's word: some browsers declare odd
	// types, and an SVG stays SVG (vector beats any raster at every size).
	head := string(data)
	if len(head) > 512 {
		head = head[:512]
	}
	if strings.Contains(ctype, "svg") || (strings.HasPrefix(strings.TrimSpace(head), "<") && strings.Contains(head, "<svg")) {
		if !strings.Contains(head, "<svg") {
			return listcore.BrandAsset{}, errBrandUnusable
		}
		if len(data) > maxSVGBytes {
			return listcore.BrandAsset{}, errBrandTooBig
		}
		return listcore.BrandAsset{Type: "image/svg+xml", Data: data}, nil
	}
	// The compressed upload is capped, but a tiny file can still declare a
	// huge canvas: bound the pixels before decoding allocates them.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return listcore.BrandAsset{}, errBrandUnusable
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > int64(maxBrandPixels) {
		return listcore.BrandAsset{}, errBrandTooBig
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return listcore.BrandAsset{}, errBrandUnusable
	}
	img = fitWithin(img, maxDim)
	var buf bytes.Buffer
	if err := nativewebp.Encode(&buf, img, nil); err != nil {
		return listcore.BrandAsset{}, err
	}
	return listcore.BrandAsset{Type: "image/webp", Data: buf.Bytes()}, nil
}

// fitWithin scales an image down so its longest side is at most maxDim,
// never upscaling.
func fitWithin(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxDim && h <= maxDim {
		return src
	}
	scale := float64(maxDim) / float64(max(w, h))
	dw, dh := int(float64(w)*scale+0.5), int(float64(h)*scale+0.5)
	if dw < 1 || dh < 1 {
		dw, dh = 1, 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	return dst
}
