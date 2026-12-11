// Package qnxifs parses and decompresses QNX IFS firmware images.
//
// It is a Go port of the Rust crate qnx-ifs. The parser handles startup
// headers, image filesystem headers and dirent chains in both byte
// orders, plus zlib, gzip, LZO1X and UCL NRV2B compressed regions.
// No filesystem I/O is performed; the caller decides how to extract.
//
// Editor adds what the Rust crate lacks: deleting and replacing
// entries and writing the image back in its original compression.
package ifs
