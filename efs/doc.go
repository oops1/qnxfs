// Package efs reads QNX embedded flash filesystem (F3S) images.
//
// An image is a run of equal erase units. Each unit holds extent
// text growing up from its start and 32-byte extent headers growing
// down from its end. Extents are addressed by logical unit number
// and header index; directories and files are chains of extents.
// Flash semantics apply: status bits only go from 1 to 0, so stale
// extents stay on flash, marked deleted or superseded.
//
// Files stored in the QNX inflator format ("iwlyfmbp", LZO or UCL
// blocks) are decompressed transparently by ReadFile.
//
// Parsing is read-only and bounded; hostile images yield errors.
// Editor deletes, replaces and adds entries; HeaderECC seals headers.
package efs
