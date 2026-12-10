package clipboard

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/draw"
	"image/png"
)

// Grenzen für Bilder: PNG-Datei und Pixel (schützt auch vor winzigen Dateien mit riesigen Maßen).
const (
	MaxPNG    = 32 << 20
	maxPixels = 32_000_000
)

var (
	ErrImage = errors.New("kein lesbares Bild oder zu groß")
	pngMagic = []byte("\x89PNG\r\n\x1a\n")
)

// dibToPNG wandelt ein Windows-DIB (BITMAPINFOHEADER oder neuer, 24/32 Bit) in PNG um.
func dibToPNG(b []byte) ([]byte, error) {
	if len(b) < 40 {
		return nil, ErrImage
	}
	u32 := func(o int) uint32 { return binary.LittleEndian.Uint32(b[o:]) }
	hdr := int(u32(0))
	w, h := int(int32(u32(4))), int(int32(u32(8)))
	bits, comp := int(binary.LittleEndian.Uint16(b[14:])), u32(16)
	topDown := h < 0
	if topDown {
		h = -h
	}
	if hdr < 40 || hdr > len(b) || w <= 0 || h <= 0 || w > maxPixels || h > maxPixels || w*h > maxPixels || bits != 24 && bits != 32 {
		return nil, ErrImage
	}
	off := hdr
	switch comp {
	case 0: // BI_RGB
	case 3: // BI_BITFIELDS: nur die übliche Reihenfolge BGRA
		if len(b) < 52 || u32(40) != 0xFF0000 || u32(44) != 0xFF00 || u32(48) != 0xFF {
			return nil, ErrImage
		}
		if hdr == 40 {
			off += 12 // Masken stehen hinter dem Kopf
		}
	default:
		return nil, ErrImage
	}
	off += int(min(u32(32), 256)) * 4 // Farbtabelle (bei 24/32 Bit nur ein Hinweis)
	bpp := bits / 8
	stride := (w*bpp + 3) &^ 3
	if off+stride*h > len(b) {
		return nil, ErrImage
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		sy := h - 1 - y
		if topDown {
			sy = y
		}
		src, dst := b[off+sy*stride:], img.Pix[y*img.Stride:]
		for x := range w {
			s, d := src[x*bpp:x*bpp+3], dst[x*4:x*4+4]
			// Der vierte Kanal ist bei CF_DIB nicht definiert (oft 0): immer deckend.
			d[0], d[1], d[2], d[3] = s[2], s[1], s[0], 255
		}
	}
	var out bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&out, img)
	return out.Bytes(), err
}

// pngToDIB liefert ein 32-Bit-DIB; Transparenz wird auf Weiß gerechnet (Paint und Co. kennen sie nicht).
func pngToDIB(b []byte) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPixels || cfg.Height > maxPixels || cfg.Width*cfg.Height > maxPixels {
		return nil, ErrImage
	}
	src, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, ErrImage
	}
	w, h := cfg.Width, cfg.Height
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, img.Bounds(), src, src.Bounds().Min, draw.Over)
	out := make([]byte, 40+w*h*4)
	le := binary.LittleEndian
	le.PutUint32(out[0:], 40)
	le.PutUint32(out[4:], uint32(w))
	le.PutUint32(out[8:], uint32(h))
	le.PutUint16(out[12:], 1)
	le.PutUint16(out[14:], 32)
	le.PutUint32(out[20:], uint32(w*h*4))
	for y := range h {
		s, d := img.Pix[y*img.Stride:], out[40+(h-1-y)*w*4:]
		for x := range w {
			d[x*4], d[x*4+1], d[x*4+2], d[x*4+3] = s[x*4+2], s[x*4+1], s[x*4], 255
		}
	}
	return out, nil
}
