package control

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/gif"

	"golang.org/x/image/webp"
)

func ticketImageSize(c image.Config) bool {
	return c.Width > 0 && c.Height > 0 && c.Width <= 8192 && c.Height <= 8192 && c.Width*c.Height <= 4<<20
}

// A bytes.Reader implements ReadByte, so gif.Decode stops at the first
// frame. Require just the GIF trailer after that frame. DecodeAll could
// allocate an unbounded sequence of full-canvas images.
func ticketGIF(data []byte) bool {
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil || !ticketImageSize(cfg) {
		return false
	}
	r := bytes.NewReader(data)
	img, err := gif.Decode(r)
	return err == nil && !img.Bounds().Empty() && r.Len() == 1 && data[len(data)-1] == 0x3b
}

// Accept a simple VP8/VP8L frame or a static VP8X + ALPH + VP8 image.
// DecodeConfig alone can stop after VP8X. Verify both the canvas and
// actual frame before any decode that can allocate a pixel buffer.
func ticketWebP(data []byte) bool {
	le := binary.LittleEndian
	if len(data) < 20 || len(data) > ticketFileLimit || string(data[:4]) != "RIFF" || le.Uint32(data[4:]) != uint32(len(data)-8) || string(data[8:12]) != "WEBP" {
		return false
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil || !ticketImageSize(cfg) {
		return false
	}
	var extended, alpha, frame bool
	for rest := data[12:]; len(rest) > 0; {
		if frame || len(rest) < 8 {
			return false
		}
		name := string(rest[:4])
		size := le.Uint32(rest[4:])
		padded := size + (size & 1)
		if size == 0 || size > ticketFileLimit || padded > uint32(len(rest)-8) || size != padded && rest[8+size] != 0 {
			return false
		}
		b := rest[8 : 8+size]
		rest = rest[8+padded:]
		switch name {
		case "VP8X":
			if extended || len(b) != 10 || le.Uint32(b) != 0x10 {
				return false
			}
			extended = true
		case "ALPH":
			if !extended || alpha || len(b) < 2 || b[0]&0xe0 != 0 || b[0]&3 > 1 || b[0]&3 == 0 && len(b) != 1+cfg.Width*cfg.Height {
				return false
			}
			alpha = true
		case "VP8 ":
			if extended != alpha || len(b) < 10 || b[0]&0x11 != 0x10 || int(le.Uint16(b[6:])) != cfg.Width || int(le.Uint16(b[8:])) != cfg.Height {
				return false
			}
			frame = true
		case "VP8L":
			if extended || len(b) < 5 || b[0] != 0x2f || b[4]&0xe0 != 0 {
				return false
			}
			frame = true
		default:
			return false
		}
	}
	if !frame {
		return false
	}
	img, err := webp.Decode(bytes.NewReader(data))
	return err == nil && img.Bounds() == image.Rect(0, 0, cfg.Width, cfg.Height)
}
