package image

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestReadEXIFOrientation(t *testing.T) {
	tags := []byte("II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	jpeg := binary.BigEndian.AppendUint16([]byte("\xff\xd8\xff\xe1"), uint16(len(tags)+8))
	png := binary.BigEndian.AppendUint32(make([]byte, 8), uint32(len(tags)))
	webp := binary.LittleEndian.AppendUint32(append(make([]byte, 12), "EXIF"...), uint32(len(tags)))
	for format, data := range map[string][]byte{
		"tiff": tags,
		"jpeg": append(append(jpeg, "Exif\x00\x00"...), tags...),
		"png":  append(append(append(png, "eXIf"...), tags...), make([]byte, 4)...),
		"webp": append(webp, tags...),
	} {
		got := ReadEXIF(bytes.NewReader(data), int64(len(data)), format)
		if got["Orientation"] != uint16(6) {
			t.Errorf("%s: %v", format, got)
		}
		if got := ReadEXIF(bytes.NewReader(data), int64(len(data)/2), format); len(got) != 0 {
			t.Errorf("partial %s: %v", format, got)
		}
	}
}
