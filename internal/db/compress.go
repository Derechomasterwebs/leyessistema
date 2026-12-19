package db

import (
	"bytes"
	"compress/zlib"
	"io"
)

// zMagic prefixes zlib-compressed payloads stored inside BLOB/TEXT columns
// so CompressText/DecompressText remain safe and self-describing.
var zMagic = []byte{'L', 'Z', '1', 0x00}

// CompressBytes compresses data using zlib BestCompression (ideal for Spanish
// legal text, typically shrinking 70-80% with ~20µs decompression overhead).
// If compression does not reduce size, the original bytes are returned as-is.
func CompressBytes(src []byte) []byte {
	if len(src) < 128 {
		return src
	}
	var buf bytes.Buffer
	buf.Grow(len(src) / 3)
	buf.Write(zMagic)
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		return src
	}
	if _, err := zw.Write(src); err != nil {
		_ = zw.Close()
		return src
	}
	if err := zw.Close(); err != nil {
		return src
	}
	if buf.Len() >= len(src) {
		return src
	}
	return buf.Bytes()
}

// DecompressBytes restores bytes previously compressed with CompressBytes.
// Plain (uncompressed) payloads without zMagic are returned unchanged.
func DecompressBytes(src []byte) []byte {
	if len(src) <= len(zMagic) || !bytes.Equal(src[:len(zMagic)], zMagic) {
		return src
	}
	zr, err := zlib.NewReader(bytes.NewReader(src[len(zMagic):]))
	if err != nil {
		return src
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return src
	}
	return out
}

// CompressText compresses a UTF-8 string into a compact byte slice.
func CompressText(s string) []byte {
	if s == "" {
		return nil
	}
	return CompressBytes([]byte(s))
}

// DecompressText restores a string from a byte slice produced by CompressText.
func DecompressText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return string(DecompressBytes(b))
}
