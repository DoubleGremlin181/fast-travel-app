package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPNGToICO(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	src.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255}) // top-left
	src.SetNRGBA(3, 1, color.NRGBA{R: 1, G: 2, B: 3, A: 4})      // bottom-right
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}

	ico, err := pngToICO(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	// ICONDIR: reserved 0, type 1 (icon), one image.
	if le.Uint16(ico[0:]) != 0 || le.Uint16(ico[2:]) != 1 || le.Uint16(ico[4:]) != 1 {
		t.Fatalf("bad ICONDIR: % x", ico[:6])
	}
	// ICONDIRENTRY: 4x2, 32 bpp, data right after the 22-byte header.
	if ico[6] != 4 || ico[7] != 2 || le.Uint16(ico[12:]) != 32 || le.Uint32(ico[18:]) != 22 {
		t.Fatalf("bad ICONDIRENTRY: % x", ico[6:22])
	}
	size := int(le.Uint32(ico[14:]))
	if len(ico) != 22+size {
		t.Fatalf("declared size %d but file has %d bytes after the header", size, len(ico)-22)
	}
	// BITMAPINFOHEADER: 40 bytes, height doubled for the mask.
	if le.Uint32(ico[22:]) != 40 || int32(le.Uint32(ico[26:])) != 4 || int32(le.Uint32(ico[30:])) != 4 {
		t.Fatalf("bad BITMAPINFOHEADER: % x", ico[22:62])
	}
	px := ico[62:]
	// Rows are bottom-up, pixels BGRA: the first row holds the source's last row.
	if got := px[3*4 : 3*4+4]; !bytes.Equal(got, []byte{3, 2, 1, 4}) {
		t.Errorf("bottom-right pixel = % x want 03 02 01 04", got)
	}
	if got := px[4*4 : 4*4+4]; !bytes.Equal(got, []byte{30, 20, 10, 255}) {
		t.Errorf("top-left pixel = % x want 1e 14 0a ff", got)
	}
	// 2 rows of colour (4 px * 4 bytes) + 2 mask rows padded to 4 bytes each.
	if want := 2*4*4 + 2*4; len(px) != want {
		t.Errorf("pixel+mask bytes = %d want %d", len(px), want)
	}

	if _, err := pngToICO([]byte("not a png")); err == nil {
		t.Error("want an error for invalid PNG data")
	}
}
