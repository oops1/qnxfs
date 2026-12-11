package ifs

import (
	"errors"
	"fmt"
)

// Sentinel errors returned by the parser.
var (
	ErrTruncated             = errors.New("data truncated while parsing")
	ErrBadStartupHeader      = errors.New("invalid QNX IFS startup header")
	ErrBadStartupHeaderZeros = errors.New("startup header zero fields not zero") // strict mode
	ErrBadImageHeader        = errors.New("invalid QNX IFS image filesystem header")
	ErrDecompressTooLarge    = errors.New("decompressed size exceeds configured limit")
	ErrLimitsExceeded        = errors.New("parsing limit exceeded")
	ErrBadOffset             = errors.New("struct field offset out of bounds")
)

// Sentinels matched by *DirentError through errors.Is.
var (
	ErrBadDirent           = errors.New("malformed image filesystem directory entry")
	ErrUnterminatedDirents = errors.New("dirent chain ended without terminating entry")
	ErrUnknownDirentType   = errors.New("directory entry has unknown file type")
)

// DirentErrorKind classifies a DirentError.
type DirentErrorKind uint8

// Dirent error kinds.
const (
	BadDirent DirentErrorKind = iota
	UnterminatedDirents
	UnknownDirentType
)

// DirentError is a directory chain error with its byte offset.
type DirentError struct {
	Kind   DirentErrorKind
	Offset int
}

func (e *DirentError) Error() string {
	switch e.Kind {
	case UnterminatedDirents:
		return fmt.Sprintf("dirent chain ended without terminating entry at offset %#x", e.Offset)
	case UnknownDirentType:
		return fmt.Sprintf("directory entry at offset %#x has unknown file type", e.Offset)
	default:
		return fmt.Sprintf("malformed image filesystem directory entry at offset %#x", e.Offset)
	}
}

// Is matches the Err* dirent sentinels and equal DirentError values.
func (e *DirentError) Is(target error) bool {
	switch target {
	case ErrBadDirent:
		return e.Kind == BadDirent
	case ErrUnterminatedDirents:
		return e.Kind == UnterminatedDirents
	case ErrUnknownDirentType:
		return e.Kind == UnknownDirentType
	}
	if t, ok := target.(*DirentError); ok {
		return t.Kind == e.Kind && t.Offset == e.Offset
	}
	return false
}

// UnknownCompressionError reports an unknown compression flags value.
type UnknownCompressionError struct {
	Flags uint8
}

func (e *UnknownCompressionError) Error() string {
	return fmt.Sprintf("unknown compression flags value 0x%02x", e.Flags)
}

// DecompressError reports a decompression backend failure.
type DecompressError struct {
	Msg string
	Err error
}

func (e *DecompressError) Error() string { return "decompression failed: " + e.Msg }

// Unwrap returns the underlying backend error, if any.
func (e *DecompressError) Unwrap() error { return e.Err }

func decompressErr(prefix string, err error) error {
	return &DecompressError{Msg: prefix + ": " + err.Error(), Err: err}
}
