package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/draw"
	"image/png"
)

// pngToICO wraps a PNG in a single-image .ico using an uncompressed 32-bit
// bitmap, the form every Windows version reads.
func pngToICO(data []byte) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)

	// Pixel data: bottom-up rows of BGRA, then a 1-bit AND mask (all zero:
	// transparency comes from the alpha channel), rows padded to 32 bits.
	maskRow := ((w + 31) / 32) * 4
	pixels := make([]byte, 0, w*h*4+maskRow*h)
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			pixels = append(pixels, c.B, c.G, c.R, c.A)
		}
	}
	pixels = append(pixels, make([]byte, maskRow*h)...)

	var out bytes.Buffer
	le := binary.LittleEndian
	// ICONDIR
	binary.Write(&out, le, [3]uint16{0, 1, 1})
	// ICONDIRENTRY (a width/height byte of 0 means 256)
	binary.Write(&out, le, [4]uint8{uint8(w), uint8(h), 0, 0})
	binary.Write(&out, le, [2]uint16{1, 32})
	binary.Write(&out, le, [2]uint32{uint32(40 + len(pixels)), 6 + 16})
	// BITMAPINFOHEADER — height is doubled: colour rows plus mask rows.
	binary.Write(&out, le, struct {
		Size          uint32
		Width, Height int32
		Planes, Bits  uint16
		Compression   uint32
		ImageSize     uint32
		XPPM, YPPM    int32
		Used, Imp     uint32
	}{Size: 40, Width: int32(w), Height: int32(h * 2), Planes: 1, Bits: 32, ImageSize: uint32(len(pixels))})
	out.Write(pixels)
	return out.Bytes(), nil
}
