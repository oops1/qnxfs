package ifs

// ImageLocation describes one bootable image inside a container.
type ImageLocation struct {
	Offset  int // startup header offset
	End     int // Offset + StoredSize
	Startup StartupHeader
}

// ScanImages lists bootable images in data, in order, non-overlapping.
//
// Only strictly valid startup headers whose stored extent fits are
// reported; nothing is decompressed. An empty result means no
// bootable image (data may still be a bare imagefs).
func ScanImages(data []byte) []ImageLocation {
	var out []ImageLocation
	for pos := 0; pos < len(data); {
		off, hdr, ok := findStartupHeader(data[pos:], false)
		if !ok {
			break
		}
		at := pos + off
		end := at + hdr.StoredSize
		if end > len(data) || end <= at {
			pos = at + 1
			continue
		}
		out = append(out, ImageLocation{Offset: at, End: end, Startup: hdr})
		pos = end
	}
	return out
}

// OpenEditorAt opens the bootable image whose startup header is at offset.
func OpenEditorAt(data []byte, startupOffset int) (*Editor, error) {
	img, err := ParseAt(data, startupOffset)
	if err != nil {
		return nil, err
	}
	return NewEditor(img)
}
