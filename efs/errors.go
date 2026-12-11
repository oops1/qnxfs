package efs

import (
	"errors"
	"fmt"
)

// Sentinel errors, usable with errors.Is.
var (
	ErrNotEFS           = errors.New("efs: not a QNX flash filesystem image")
	ErrTruncated        = errors.New("efs: data truncated")
	ErrBadUnit          = errors.New("efs: malformed unit")
	ErrNoBoot           = errors.New("efs: boot info not found")
	ErrBadBoot          = errors.New("efs: malformed boot info")
	ErrBadPointer       = errors.New("efs: extent pointer out of range")
	ErrBadExtent        = errors.New("efs: malformed extent")
	ErrBadDirent        = errors.New("efs: malformed directory entry")
	ErrLoop             = errors.New("efs: extent chain loop")
	ErrTooDeep          = errors.New("efs: directory nesting too deep")
	ErrLimitsExceeded   = errors.New("efs: parsing limit exceeded")
	ErrNotFile          = errors.New("efs: entry has no content")
	ErrFileTooLarge     = errors.New("efs: file exceeds size limit")
	ErrBadInflator      = errors.New("efs: malformed inflator data")
	ErrUnknownCompress  = errors.New("efs: unknown inflator compression type")
	ErrDecompressFailed = errors.New("efs: block decompression failed")
)

// PointerError locates a failure at an extent pointer.
type PointerError struct {
	Ptr ExtPtr
	Err error
}

func (e *PointerError) Error() string {
	return fmt.Sprintf("%v at extent %d:%d", e.Err, e.Ptr.Logical, e.Ptr.Index)
}

// Unwrap returns the sentinel.
func (e *PointerError) Unwrap() error { return e.Err }

func ptrErr(p ExtPtr, err error) error { return &PointerError{Ptr: p, Err: err} }
