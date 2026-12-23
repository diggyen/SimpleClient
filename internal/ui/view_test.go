package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"testing"
)

// The picture that arrives is the screen's, at the size asked for.
func TestEncodeFrame(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	FillRect(img, img.Rect, color.RGBA{R: 32, G: 64, B: 96, A: 255})
	FillRect(img, image.Rect(960, 540, 1920, 1080), color.RGBA{R: 200, G: 40, B: 60, A: 255})
	for _, width := range []int{0, 1600, 640, 641} {
		b, err := encodeFrame(img, width)
		if err != nil {
			t.Fatal(err)
		}
		pic, err := jpeg.Decode(bytes.NewReader(b[5:]))
		if err != nil {
			t.Fatal(err)
		}
		w, h := pic.Bounds().Dx(), pic.Bounds().Dy()
		if (width > 0 && w != width) || (width == 0 && w != 1920) || int(b[1])<<8|int(b[2]) != w || int(b[3])<<8|int(b[4]) != h {
			t.Errorf("width %d: %dx%d, header %v", width, w, h, b[:5])
		}
		for _, c := range []struct {
			x, y int
			want color.RGBA
		}{{w / 4, h / 4, color.RGBA{R: 32, G: 64, B: 96}}, {w * 3 / 4, h * 3 / 4, color.RGBA{R: 200, G: 40, B: 60}},
			{w * 3 / 4, h / 4, color.RGBA{R: 32, G: 64, B: 96}}} {
			r, g, b, _ := pic.At(c.x, c.y).RGBA()
			if !near(r, c.want.R) || !near(g, c.want.G) || !near(b, c.want.B) {
				t.Errorf("width %d: at %d,%d %d %d %d, want %v", width, c.x, c.y, r>>8, g>>8, b>>8, c.want)
			}
		}
	}
}

func near(got uint32, want uint8) bool {
	d := int(got>>8) - int(want)
	return d > -6 && d < 6
}

func BenchmarkEncodeFrame(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for i := range img.Pix {
		img.Pix[i] = uint8(i>>9) + uint8(rand.IntN(8))
	}
	for range b.N {
		_, _ = encodeFrame(img, viewWidth)
	}
}
