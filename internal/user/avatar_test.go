package user

import (
	"bytes"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func encode(t *testing.T, format string, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var b bytes.Buffer
	var err error
	switch format {
	case "png":
		err = png.Encode(&b, img)
	case "jpeg":
		err = jpeg.Encode(&b, img, nil)
	case "gif":
		err = gif.Encode(&b, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCheckAvatar(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		mime string // empty means rejected
	}{
		{"png", encode(t, "png", 64, 64), "image/png"},
		{"jpeg", encode(t, "jpeg", 1024, 1024), "image/jpeg"},
		{"too wide", encode(t, "png", 1025, 10), ""},
		{"too tall", encode(t, "jpeg", 10, 2000), ""},
		{"gif", encode(t, "gif", 10, 10), ""},
		{"text", []byte("hello, i am not a picture"), ""},
		{"broken png", append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 20)...), ""},
	}
	for _, tt := range tests {
		got, _, msg := checkAvatar(tt.data, 1024)
		if got != tt.mime || (tt.mime == "") == (msg == "") {
			t.Errorf("%s: got %q %q", tt.name, got, msg)
		}
	}
}

// What rides along with the pixels does not reach the workspace.
func TestAvatarDropsMetadata(t *testing.T) {
	plain := encode(t, "jpeg", 8, 8)
	// an APP1 Exif segment right after SOI, like a phone writes it
	exif := append([]byte{0xff, 0xe1, 0x00, 0x16}, "Exif\x00\x00GPS-41.0N29.0E"...)
	withExif := append(append(append([]byte{}, plain[:2]...), exif...), plain[2:]...)
	withTail := append(encode(t, "png", 8, 8), "secret tail"...)
	for name, data := range map[string][]byte{"jpeg exif": withExif, "png tail": withTail} {
		typ, out, msg := checkAvatar(data, 1024)
		if msg != "" || bytes.Contains(out, []byte("GPS")) || bytes.Contains(out, []byte("secret")) {
			t.Fatalf("%s: %q %q", name, typ, msg)
		}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(out)); err != nil || cfg.Width != 8 {
			t.Fatalf("%s: output does not decode: %v", name, err)
		}
	}
}
