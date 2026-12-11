package ifs

import (
	"bytes"
	"errors"
)

// ParseOptions tunes parsing; zero Limits fields select defaults.
//
// By default non-zero reserved startup fields are accepted.
// StrictStartupHeader rejects them; LenientStartupHeader also
// ignores flags2 and wins over StrictStartupHeader.
type ParseOptions struct {
	Limits               Limits
	LenientStartupHeader bool
	StrictStartupHeader  bool
}

// Checksums is a stored and recomputed trailer checksum pair.
type Checksums struct {
	Stored, Computed uint32
}

// Valid reports whether the stored checksum matches.
func (c Checksums) Valid() bool { return c.Stored == c.Computed }

// Image is a parsed QNX IFS image.
type Image struct {
	Startup       *StartupHeader // nil for bare imagefs
	StartupOffset int
	HeaderOffset  int // offset of imagefs header within Filesystem
	Header        ImageHeader
	Endian        Endian
	Entries       []Entry
	Omitted       []OmittedDirent
	Filesystem    []byte // decompressed (owned) or a sub-slice of the input
	GzipFramed    bool   // compressed region used gzip framing

	source []byte
}

type imageParts struct {
	headerOffset int
	header       ImageHeader
	endian       Endian
	entries      []Entry
	omitted      []OmittedDirent
}

// Parse parses an image with default options.
func Parse(data []byte) (*Image, error) {
	return ParseWithOptions(data, ParseOptions{})
}

// ParseWithLimits parses an image bounded by limits.
func ParseWithLimits(data []byte, limits Limits) (*Image, error) {
	return ParseWithOptions(data, ParseOptions{Limits: limits})
}

// ParseWithOptions parses a bootable or bare image.
func ParseWithOptions(data []byte, opts ParseOptions) (*Image, error) {
	limits := opts.Limits.withDefaults()
	// A bare imagefs at the start takes precedence.
	if bytes.HasPrefix(data, []byte(ImageSignature)) {
		return ParseImagefsWithLimits(data, limits)
	}
	off, startup, ok := findStartupHeader(data, checkFor(opts))
	if !ok {
		return nil, ErrBadStartupHeader
	}
	return parseFromStartup(data, off, startup, limits)
}

// ParseAt parses a bootable image whose startup header is at startupOffset.
func ParseAt(data []byte, startupOffset int) (*Image, error) {
	startup, err := ParseStartupHeader(data, startupOffset)
	if err != nil {
		return nil, err
	}
	return parseFromStartup(data, startupOffset, startup, DefaultLimits())
}

func parseFromStartup(data []byte, startupOffset int, startup StartupHeader, limits Limits) (*Image, error) {
	startupEnd := startupOffset + startup.StartupSize
	storedEnd := startupOffset + startup.StoredSize
	if startupOffset < 0 || startupEnd < startupOffset || storedEnd < startupOffset {
		return nil, ErrBadStartupHeader
	}
	if storedEnd > len(data) {
		return nil, ErrTruncated
	}

	declared := int(startup.ImagefsSize) // 0 means unknown

	var fs []byte
	var searchStart int
	gz := false
	if startup.Compress == CompressNone {
		sliceEnd := storedEnd
		if declared != 0 {
			sliceEnd = startupEnd + declared
			if sliceEnd > storedEnd {
				return nil, ErrBadStartupHeader
			}
		}
		fs = data[:sliceEnd]
		searchStart = startupEnd
	} else {
		region := data[startupEnd:storedEnd]
		gz = startup.Compress == CompressZlib && isGzip(region)
		decoded, err := DecompressRegion(region, startup.Compress, limits)
		if err != nil {
			return nil, err
		}
		if declared != 0 {
			if len(decoded) < declared {
				return nil, ErrTruncated
			}
			decoded = decoded[:declared]
		}
		fs = decoded
	}
	searchStart = min(searchStart, len(fs))

	var errs candidateErrors
	for _, rel := range FindImageHeaderMatches(fs[searchStart:]) {
		parts, err := filesystemParts(fs, searchStart+rel, limits)
		if err != nil {
			errs.record(err)
			continue
		}
		s := startup
		return &Image{
			Startup:       &s,
			StartupOffset: startupOffset,
			HeaderOffset:  parts.headerOffset,
			Header:        parts.header,
			Endian:        parts.endian,
			Entries:       parts.entries,
			Omitted:       parts.omitted,
			Filesystem:    fs,
			GzipFramed:    gz,
			source:        data,
		}, nil
	}
	return nil, errs.finish()
}

// ParseImagefs parses a bare imagefs, trying each signature match.
func ParseImagefs(data []byte) (*Image, error) {
	return ParseImagefsWithLimits(data, DefaultLimits())
}

// ParseImagefsWithLimits is ParseImagefs bounded by limits.
func ParseImagefsWithLimits(data []byte, limits Limits) (*Image, error) {
	limits = limits.withDefaults()
	var errs candidateErrors
	for _, off := range FindImageHeaderMatches(data) {
		img, err := imagefsParts(data, off, limits)
		if err == nil {
			return img, nil
		}
		errs.record(err)
	}
	return nil, errs.finish()
}

// ParseImagefsAt parses a bare imagefs whose header is at offset.
func ParseImagefsAt(data []byte, offset int) (*Image, error) {
	return ParseImagefsAtWithLimits(data, offset, DefaultLimits())
}

// ParseImagefsAtWithLimits is ParseImagefsAt bounded by limits.
func ParseImagefsAtWithLimits(data []byte, offset int, limits Limits) (*Image, error) {
	return imagefsParts(data, offset, limits.withDefaults())
}

func imagefsParts(data []byte, headerOffset int, limits Limits) (*Image, error) {
	parts, err := filesystemParts(data, headerOffset, limits)
	if err != nil {
		return nil, err
	}
	return &Image{
		HeaderOffset: parts.headerOffset,
		Header:       parts.header,
		Endian:       parts.endian,
		Entries:      parts.entries,
		Omitted:      parts.omitted,
		Filesystem:   data,
		source:       data,
	}, nil
}

func filesystemParts(slice []byte, headerOffset int, limits Limits) (*imageParts, error) {
	header, endian, err := ParseImageHeader(slice, headerOffset)
	if err != nil {
		return nil, err
	}
	if len(header.RawMountpoint) > limits.MaxMountpointLen {
		return nil, ErrLimitsExceeded
	}
	entries, omitted, err := parseDirentsBounded(slice, headerOffset,
		headerOffset+header.DirOffset, headerOffset+header.HdrDirSize,
		headerOffset+header.ImageSize, endian, limits)
	if err != nil {
		return nil, err
	}
	return &imageParts{headerOffset, header, endian, entries, omitted}, nil
}

// span returns b[begin:end] when the range lies inside b.
func span(b []byte, begin, end int) ([]byte, bool) {
	if begin < 0 || end < begin || end > len(b) {
		return nil, false
	}
	return b[begin:end], true
}

// FileBytes returns the contents of a regular file entry.
func (img *Image) FileBytes(e *Entry) ([]byte, bool) {
	if e == nil || e.Kind != KindFile || e.Offset < 0 || e.Size < 0 {
		return nil, false
	}
	imageEnd := img.HeaderOffset + img.Header.ImageSize
	begin := img.HeaderOffset + e.Offset
	end := begin + e.Size
	if begin < 0 || end < begin || end > imageEnd {
		return nil, false
	}
	return span(img.Filesystem, begin, end)
}

// StartupBytes returns the startup program bytes.
func (img *Image) StartupBytes() ([]byte, bool) {
	if img.Startup == nil {
		return nil, false
	}
	begin := img.StartupOffset + img.Startup.HeaderSize
	end := img.StartupOffset + img.Startup.StartupSize
	return span(img.source, begin, end)
}

// RawBytes returns the complete input passed to the parser.
func (img *Image) RawBytes() []byte { return img.source }

// TotalSize returns the image size within RawBytes.
func (img *Image) TotalSize() int {
	if img.Startup != nil {
		return img.StartupOffset + img.Startup.StoredSize
	}
	return img.HeaderOffset + img.Header.ImageSize
}

// ImageChecksum returns the filesystem trailer checksum pair.
func (img *Image) ImageChecksum() (Checksums, bool) {
	total := img.Header.ImageSize
	if total < 8 || total%4 != 0 {
		return Checksums{}, false
	}
	start := img.HeaderOffset
	dataEnd := start + total - 4
	trailer, ok := span(img.Filesystem, dataEnd, dataEnd+4)
	if !ok {
		return Checksums{}, false
	}
	region, ok := span(img.Filesystem, start, dataEnd)
	if !ok {
		return Checksums{}, false
	}
	return Checksums{
		Stored:   img.Endian.order().Uint32(trailer),
		Computed: ChecksumRegion(region, img.Endian),
	}, true
}

// StartupChecksum returns the startup trailer checksum pair.
func (img *Image) StartupChecksum() (Checksums, bool) {
	if img.Startup == nil {
		return Checksums{}, false
	}
	size := img.Startup.StartupSize
	if size < 8 || size%4 != 0 {
		return Checksums{}, false
	}
	begin := img.StartupOffset
	dataEnd := begin + size - 4
	trailer, ok := span(img.source, dataEnd, dataEnd+4)
	if !ok {
		return Checksums{}, false
	}
	region, ok := span(img.source, begin, dataEnd)
	if !ok {
		return Checksums{}, false
	}
	return Checksums{
		Stored:   img.Startup.Endian.order().Uint32(trailer),
		Computed: ChecksumRegion(region, img.Startup.Endian),
	}, true
}

// ChecksumRegion sums 32-bit words in b and negates the result.
func ChecksumRegion(b []byte, endian Endian) uint32 {
	o := endian.order()
	var sum uint32
	for i := 0; i+4 <= len(b); i += 4 {
		sum += o.Uint32(b[i:])
	}
	return -sum
}

// candidateErrors keeps the most informative candidate error.
type candidateErrors struct {
	first, substantive error
}

func (c *candidateErrors) record(err error) {
	if c.substantive == nil && !errors.Is(err, ErrBadImageHeader) && !errors.Is(err, ErrTruncated) {
		c.substantive = err
	}
	if c.first == nil {
		c.first = err
	}
}

func (c *candidateErrors) finish() error {
	if c.substantive != nil {
		return c.substantive
	}
	if c.first != nil {
		return c.first
	}
	return ErrBadImageHeader
}
