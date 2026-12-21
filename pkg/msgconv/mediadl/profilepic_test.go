package mediadl

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func encodePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, h/2, color.NRGBA{R: 255, A: 255})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPrepareProfilePicture(t *testing.T) {
	for _, tc := range []struct {
		name         string
		w, h         int
		expectedSide int
	}{
		{"landscape crop", 600, 400, 400},
		{"portrait crop", 300, 900, 300},
		{"downscale", 2000, 1500, ProfilePictureMaxSide},
		{"square", 512, 512, 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := PrepareProfilePicture(encodePNG(t, tc.w, tc.h))
			if err != nil {
				t.Fatal(err)
			}
			cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
			if err != nil {
				t.Fatal(err)
			} else if format != "jpeg" {
				t.Fatalf("expected jpeg, got %s", format)
			} else if cfg.Width != tc.expectedSide || cfg.Height != tc.expectedSide {
				t.Fatalf("expected %dx%d, got %dx%d", tc.expectedSide, tc.expectedSide, cfg.Width, cfg.Height)
			}
			if _, err = jpeg.Decode(bytes.NewReader(out)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrepareProfilePictureRejects(t *testing.T) {
	if _, err := PrepareProfilePicture(encodePNG(t, 100, 400)); !errors.Is(err, ErrProfilePictureTooSmall) {
		t.Fatalf("expected too small error, got %v", err)
	}
	if _, err := PrepareProfilePicture([]byte("not an image")); err == nil {
		t.Fatal("expected error for invalid image")
	}
}
