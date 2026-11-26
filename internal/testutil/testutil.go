// Package testutil loads the Mailgun fixtures as HTTP requests.
package testutil

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	SigningKey = "test-signing-key"
	// Timestamp is the fixtures' signing time; tests must set their clock to it.
	Timestamp = int64(1795671528)
)

func fixturePath(name string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "testdata", "mailgun", name+".form")
}

// FixtureValues returns the fixture's form fields for tests that need to
// tamper with them.
func FixtureValues(t testing.TB, name string) url.Values {
	t.Helper()
	b, err := os.ReadFile(fixturePath(name))
	if err != nil {
		t.Fatal(err)
	}
	v, err := url.ParseQuery(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Sign sets the signature field for the values' timestamp and token.
func Sign(key string, v url.Values) {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(v.Get("timestamp") + v.Get("token")))
	v.Set("signature", hex.EncodeToString(mac.Sum(nil)))
}

// PostValues makes a urlencoded POST of the values.
func PostValues(v url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/inbound", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// FixturePost is the .form file as an urlencoded POST.
func FixturePost(t testing.TB, name string) *http.Request {
	t.Helper()
	return PostValues(FixtureValues(t, name))
}

// File is one multipart file part.
type File struct {
	Field, Filename string
	Data            []byte
}

// MultipartPostFiles is the fixture's fields as multipart/form-data plus the given file parts.
func MultipartPostFiles(t testing.TB, name string, v url.Values, files []File) *http.Request {
	t.Helper()
	if v == nil {
		v = FixtureValues(t, name)
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, vals := range v {
		for _, val := range vals {
			if err := w.WriteField(k, val); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range files {
		h := make(map[string][]string)
		h["Content-Disposition"] = []string{`form-data; name="` + f.Field + `"; filename="` + f.Filename + `"`}
		h["Content-Type"] = []string{"image/png"}
		p, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(p, bytes.NewReader(f.Data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/inbound", &buf)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

// MultipartPost is the fixture as multipart/form-data with each file part
// named logo.png, e.g. "attachment-1" → the PNG bytes.
func MultipartPost(t testing.TB, name string, files map[string][]byte) *http.Request {
	t.Helper()
	var fs []File
	for k, d := range files {
		fs = append(fs, File{Field: k, Filename: "logo.png", Data: d})
	}
	return MultipartPostFiles(t, name, nil, fs)
}
