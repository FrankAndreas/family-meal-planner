package apitest

// Invented pictures for the photo tests: a phone photo with the metadata a phone writes, and an iPhone's HEIC. Made
// here, never copied from a real photo.

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"

	"github.com/davidbyttow/govips/v2/vips"
)

// Image is a w x h picture: orange, with a dark square in its top left corner.
func Image(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{200, 120, 40, 255}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, 0, w/4, h/4), image.NewUniform(color.RGBA{20, 20, 20, 255}), image.Point{}, draw.Src)
	return img
}

// JPEG is a JPEG of the invented picture; orientation (EXIF, 1 to 8; 0: none) says how to turn it, and gps adds a
// position (47 N), as phones do.
func JPEG(w, h, orientation int, gps bool) []byte {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, Image(w, h), &jpeg.Options{Quality: 90}); err != nil {
		panic(err)
	}
	if orientation == 0 && !gps {
		return out.Bytes()
	}
	jpegBytes := out.Bytes()
	// SOI, then the EXIF segment, then the rest
	return append(append(append([]byte{}, jpegBytes[:2]...), exifSegment(orientation, gps)...), jpegBytes[2:]...)
}

// exifSegment is an APP1 segment with a little-endian TIFF: IFD0 with the orientation and a pointer to a GPS IFD with
// the latitude's reference.
func exifSegment(orientation int, gps bool) []byte {
	type entry struct {
		tag, kind uint16
		count     uint32
		value     [4]byte
	}
	var entries []entry
	if orientation != 0 {
		e := entry{tag: 0x0112, kind: 3, count: 1}
		binary.LittleEndian.PutUint16(e.value[:], uint16(orientation))
		entries = append(entries, e)
	}
	ifd0 := 8
	gpsAt := ifd0 + 2 + 12*(len(entries)+1) + 4
	if gps {
		e := entry{tag: 0x8825, kind: 4, count: 1}
		binary.LittleEndian.PutUint32(e.value[:], uint32(gpsAt))
		entries = append(entries, e)
	}
	tiff := &bytes.Buffer{}
	tiff.WriteString("II")
	binary.Write(tiff, binary.LittleEndian, uint16(42))
	binary.Write(tiff, binary.LittleEndian, uint32(ifd0))
	binary.Write(tiff, binary.LittleEndian, uint16(len(entries)))
	for _, e := range entries {
		binary.Write(tiff, binary.LittleEndian, e.tag)
		binary.Write(tiff, binary.LittleEndian, e.kind)
		binary.Write(tiff, binary.LittleEndian, e.count)
		tiff.Write(e.value[:])
	}
	binary.Write(tiff, binary.LittleEndian, uint32(0))
	if gps {
		binary.Write(tiff, binary.LittleEndian, uint16(1))
		binary.Write(tiff, binary.LittleEndian, uint16(1)) // GPSLatitudeRef
		binary.Write(tiff, binary.LittleEndian, uint16(2)) // ASCII
		binary.Write(tiff, binary.LittleEndian, uint32(2))
		tiff.Write([]byte{'N', 0, 0, 0})
		binary.Write(tiff, binary.LittleEndian, uint32(0))
	}
	body := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segment := []byte{0xff, 0xe1, 0, 0}
	binary.BigEndian.PutUint16(segment[2:], uint16(len(body)+2))
	return append(segment, body...)
}

// HasExif says whether a JPEG holds an EXIF segment (the metadata with a phone's position).
func HasExif(jpegBytes []byte) bool {
	for i := 2; i+4 <= len(jpegBytes) && jpegBytes[i] == 0xff; {
		marker := jpegBytes[i+1]
		if marker == 0xda { // the picture itself
			return false
		}
		size := int(binary.BigEndian.Uint16(jpegBytes[i+2:]))
		if marker == 0xe1 && bytes.HasPrefix(jpegBytes[i+4:], []byte("Exif")) {
			return true
		}
		i += 2 + size
	}
	return false
}

// HEIC is an iPhone-style HEIC of the invented picture, made with libvips (pictures.Start must have run).
func HEIC(w, h int) ([]byte, error) {
	img, err := vips.Black(w, h)
	if err != nil {
		return nil, err
	}
	defer img.Close()
	// Three bands: an RGB picture is what a phone takes
	if err := img.ToColorSpace(vips.InterpretationSRGB); err != nil {
		return nil, err
	}
	params := vips.NewHeifExportParams()
	params.Quality = 50
	// The fastest encoding: the picture is flat
	params.Effort = 0
	data, _, err := img.ExportHeif(params)
	return data, err
}

// BombPNG is a small PNG that decodes into a w x h picture of black (1 bit a pixel): a decompression bomb for a
// size beyond the limit, a few KB for a giant picture.
func BombPNG(w, h int) []byte {
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		binary.Write(&out, binary.BigEndian, uint32(len(data)))
		body := append([]byte(kind), data...)
		out.Write(body)
		binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(body))
	}
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:], uint32(w))
	binary.BigEndian.PutUint32(header[4:], uint32(h))
	header[8], header[9] = 1, 0 // 1 bit, grey
	chunk("IHDR", header)
	var packed bytes.Buffer
	zipper := zlib.NewWriter(&packed)
	row := make([]byte, 1+(w+7)/8) // filter byte 0, then the pixels
	for range h {
		zipper.Write(row)
	}
	zipper.Close()
	chunk("IDAT", packed.Bytes())
	chunk("IEND", nil)
	return out.Bytes()
}
