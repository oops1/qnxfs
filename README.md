**English** | [Русский](README.ru.md)

# qnxfs

Go library and command-line tool for parsing and editing QNX IFS (Image File System) firmware images, and for reading QNX EFS (embedded flash filesystem) images with same-size content replacement.

- `ifs` - parser and editor for QNX IFS images.
- `efs` - parser for QNX EFS (F3S) flash filesystem images; file content can be replaced in place with content of the same size.
- `lzo`, `ucl` - pure-Go LZO1X and UCL NRV2B block decoders and encoders.
- `cmd/qnxfs` - command-line tool.
- `cmd/ifsmanager` - graphical image manager ("IFS Manager"), a separate Go module.

The library and the CLI use only the Go standard library (no cgo). The `ifs` and `efs` packages never touch the file system: bytes in, bytes out.

Tested on real-world automotive QNX 6.x images (LZO and UCL).

## Features

- Parses the startup header and the `imagefs` header, follows the dirent chain; both byte orders.
- Compression: none, zlib, gzip, LZO1X and UCL NRV2B (chunked regions).
- Checksums of the startup header and of the image are computed and verified.
- Hostile-input limits (decompressed size, entry count, mountpoint length); mutated and random inputs are covered by tests and must not panic.
- `Editor`: read, delete (files, links, devices, directory trees) and replace files; the image is written back in its original compression.
- Untouched LZO/UCL compressed chunks are reused verbatim, so a small edit changes only a few blocks.
- Data that follows the image in the file is never shifted: the image may grow only into the padding after it (`ErrNoSpace` otherwise), see `Slack`.
- Multi-image containers (for example a flash dump with a main and a backup boot image): `ScanImages`, `OpenEditorAt`.
- LZO1X and UCL NRV2B encoders in pure Go, usable on their own.
- Package `efs`: units, boot info, extents, directory tree, supersede chains, inflator LZO/UCL compressed files. Verified on real-world images that contain no deleted, superseded or compressed entries; those paths are covered by synthetic tests only. `efs.OpenEditor`: in-place replacement of a file's content with content of exactly the same size.

## Install

Library:

```
go get github.com/oops1/qnxfs
```

Command-line tool:

```
go install github.com/oops1/qnxfs/cmd/qnxfs@latest
```

Requires Go 1.24 or newer.

## Library quick start

Parse, list, read:

```go
import "github.com/oops1/qnxfs/ifs"

data, _ := os.ReadFile("boot.ifs")
img, err := ifs.Parse(data) // boot image, or a bare imagefs from the start of data
if err != nil {
	log.Fatal(err)
}
fmt.Println(img.Header.Mountpoint, len(img.Entries))
for i := range img.Entries {
	e := &img.Entries[i]
	if e.Kind == ifs.KindFile {
		content, _ := img.FileBytes(e)
		fmt.Println(e.Path, len(content))
	}
}
if c, ok := img.ImageChecksum(); ok && !c.Valid() {
	fmt.Println("image checksum mismatch")
}
```

A bare `imagefs` preceded by foreign bytes is read with `ifs.ParseImagefs`. `ifs.ParseWithLimits` and `ifs.DefaultLimits` control the hostile-input limits.

Edit and save:

```go
ed, err := ifs.OpenEditor(data) // or ifs.NewEditor(img)
if err != nil {
	log.Fatal(err)
}
if err := ed.Delete("etc/motd"); err != nil { /* ... */ }             // file, link, device, empty directory
n, err := ed.DeleteTree("usr/share/doc")                                 // directory with its contents
info, err := ed.Replace("etc/config", []byte("new content\n"))           // regular files only
if info.BootFile {
	log.Println("warning: a boot file was replaced")
}
out, err := ed.Bytes() // the whole container: prefix, startup, filesystem, tail
os.WriteFile("boot-new.ifs", out, 0o644)
```

`ed.Image()` is the current parsed view after each edit (read-only). Errors are compared with `errors.Is`: `ifs.ErrNotFound`, `ifs.ErrNotFile`, `ifs.ErrDirNotEmpty`, `ifs.ErrTooLarge`, `ifs.ErrNoSpace`. Paths are written without a leading `/` (a leading `/` is accepted and stripped). The editor works on copies; the input `[]byte` and `*Image` are not modified.

Other editor methods: `ed.ReadFile(path)`, `ed.Lookup(path)`, `ed.Dirty()`, `ed.StoredSize()` (new `stored_size`), `ed.ReusedChunks()` (how many original LZO/UCL blocks were carried over without recompression), `ed.Slack()` (bytes of padding available for growth before the following data; `bounded == false` if the image ends at the end of the file or is a bare `imagefs`; a negative value means `Bytes()` will return `ErrNoSpace`).

The codecs can be used directly:

```go
packed := lzo.Compress(src)
plain, err := lzo.Decompress(packed, maxOut)
packed = ucl.CompressNRV2B(src)
plain, err = ucl.DecompressNRV2B(packed, maxOut)
```

## EFS quick start

```go
import "github.com/oops1/qnxfs/efs"

data, _ := os.ReadFile("flash.efs")
if !efs.Detect(data) {
	log.Fatal("not an EFS image")
}
img, err := efs.Parse(data)
if err != nil {
	log.Fatal(err)
}
fmt.Println(img.Mountpoint, len(img.Units), "units")
for i := range img.Entries {
	e := &img.Entries[i]
	if e.Kind == efs.KindFile {
		content, _ := img.ReadFile(e) // inflator data is decompressed; ReadFileRaw gives stored bytes
		fmt.Println(e.Path, len(content), e.Compressed)
	}
}
st := img.Stats() // used, free and reclaimable bytes, extent and entry counters
```

`efs.ParseWithLimits` and `efs.DefaultLimits` control the hostile-input limits. Entries that cannot be read are listed in `img.Omitted` instead of failing the whole parse.

### Same-size replacement

```go
ed, err := efs.OpenEditor(data) // private copy; data is not modified
if err != nil {
	log.Fatal(err)
}
e, _ := ed.Lookup("etc/config.txt")
content := bytes.Repeat([]byte{' '}, e.Size) // must be exactly e.Size bytes
if err := ed.ReplaceSameSize("etc/config.txt", content); err != nil {
	log.Fatal(err) // ErrSizeMismatch, ErrCompressed, ErrNotFile, ErrNotFound, ErrUnsupportedLayout
}
os.WriteFile("flash-new.efs", ed.Bytes(), 0o644)
```

`ReplaceSameSize` overwrites the stored bytes of a regular file across its existing data extents, in chain order. Nothing else changes: extent headers, directory entries, stat fields, unit headers and all other bytes of the image stay as they were, so the output has the input's length and differs only inside the file's extents. Only the same size is supported because the ECC field of the extent headers is not understood, so no header can be rewritten; on real images that field does not depend on the extent text. Inflator-compressed files are refused with `ErrCompressed` (recompressing to an exact stored size is not attempted). Files whose text is shared with or overlaps another extent, and XIP extents, are refused with `ErrUnsupportedLayout`. The edit is all-or-nothing: the result is re-parsed and must list the same entries with the same extents. `ed.Image()`, `ed.ReadFile`, `ed.Dirty()` work as in the IFS editor; an unmodified editor returns the original bytes.

**Untested on hardware - use at your own risk.** The per-unit MD5 stored in the unit header is not updated: on the real images examined it is identical for the same logical unit across images with different content, so it does not cover the data. No other checksum over extent text is known.

## Editing policy and caveats

The guiding rule is minimal disturbance. Executables in an IFS run in place (XIP) and may be tied to their address, so:

- Data of unmodified files is never moved; the start of the dirent area and `dir_offset` do not change.
- **Delete** cuts the dirent out of the chain, shifting later entries up, and zero-fills the freed tail; `hdr_dir_size` stays as it was. The file data is zeroed unless the same extent is used by another remaining file.
- **Replace**: if the new content fits into the old extent (up to the next occupied extent or the trailer) and the extent is not shared, it is written in place and the rest of the old size is zeroed. The last extent of the image may grow in place. Otherwise the content is appended to the end of the image (4096 alignment if the old file sat on a page boundary, otherwise 4), the old extent is zeroed, and `image_size` grows. Empty content is always written in place with size 0. The path, `mtime` and dirent size are kept.
- **Boot files**: if the inode of the replaced file is `boot_ino` or `script_ino`, `ReplaceInfo.BootFile` is true. Moving such a file (or any XIP executable linked for a fixed address) can make the image unbootable.
- **Startup header** is edited in its own byte order: `stored_size` is recomputed; `imagefs_size` (if it was non-zero) changes by the same amount as the length of the decompressed filesystem region; when the filesystem grows, `ram_size` grows by the same amount (it is never decreased).
- **Checksums**: the image trailer is always recomputed after an edit (even if it was wrong in the original). The startup trailer is recomputed only if it was valid in the original; otherwise its bytes are left as they were.
- **Compression** is preserved: zlib (best compression) or gzip if the original used gzip framing; LZO and UCL as a chain of blocks `[length u16 BE][block]...[0]`, each block decompressing to at most 64 KiB; if a compressed block does not fit in a u16, the input piece is split in half. Every block is verified by decompressing it back. A zlib/gzip stream is recompressed as a whole and will not match the original byte for byte, only the content matches.
- **LZO/UCL chunk reuse**: on open the editor remembers the original chain: for each block its compressed bytes and the range of the decompressed region it produced. In `Bytes()` a block whose range lies entirely inside the new region and whose bytes are unchanged is copied as is; only the gaps between such blocks are recompressed. The project's compressor is about 2% weaker than the stock one (lzo1x_999), but an edit of one file changes only a few blocks: the one holding the file, the dirent block (if changed) and the last block, which holds the image trailer and changes on every edit. Blocks are tied to their position: if data shifted (an appended tail, image growth), those blocks are simply recompressed. If block-wise decompression does not match the region, reuse is disabled and the region is recompressed as a whole. The result is deterministic.
- **Data after the image is not shifted.** If something follows the boot image's `stored_size` (often the next image at a fixed flash address), the file length does not change: the image can grow only into the leading filler (`0xFF` or `0x00`) after it, otherwise `Bytes()` returns `ErrNoSpace` with "needed / available" numbers. When the image shrinks, the difference is filled with the same filler (or `0xFF` if there was none). An image that ends at the end of the file can grow and shrink freely. For a bare `imagefs`, everything after `image_size` is still shifted along with the growth.
- Container bytes before the startup header, data after the image (subject to the rule above), and filesystem-region bytes before the `imagefs` header and after `image_size` are preserved as is.
- An unmodified editor (`Dirty() == false`) returns exactly the original bytes from `Bytes()`.
- **EFS** supports only same-size replacement of uncompressed regular files (see above); the per-unit MD5 and the extent header ECC are not touched. Untested on hardware.
- **No new files yet.** Adding files would require growing the dirent area and shifting data. There is no rename either.

Recompressed blocks are verified only by this project's own decoders, not by the vendor's boot code. Test every edited image on the real hardware, and keep the original. You use the tool at your own risk.

## Multiple images in one file

Flash images often contain several boot images in a row (for example a main and a backup one, aligned to a block boundary, with `0xFF` filler between them).

```go
locs := ifs.ScanImages(data) // in order, without decompression
for i, loc := range locs {
	fmt.Println(i+1, loc.Offset, loc.End, loc.Startup.Compress)
}
ed, err := ifs.OpenEditorAt(data, locs[1].Offset) // ParseAt + NewEditor
out, err := ed.Bytes()                             // the whole file, other images in place
```

`ScanImages` looks for strictly valid startup headers whose `stored_size` fits in the data and continues the search from the end of each image found, so look-alike bytes inside an image are not taken for a new one. An empty result means there are no boot images (the file may be a bare `imagefs`). The editor edits any one of the images; everything before its startup header (including earlier images) and everything after it is preserved.

## Command-line tool

```
qnxfs info    IMAGE                      headers, compression, checksums, slack, counts
qnxfs ls      IMAGE                      mode, uid/gid, size, offset, path (link -> target)
qnxfs cat     [-raw] IMAGE PATH          file content to stdout
qnxfs extract IMAGE DIR                  regular files and directories into DIR
qnxfs rm      [-r] [-o OUT] IMAGE PATH...   delete (IFS only)
qnxfs replace [-o OUT] IMAGE PATH FILE   replace PATH content with a local file (EFS: same size only)
```

The format is detected from the content: an EFS flash filesystem is read as EFS, anything else as IFS.

| Flag | Applies to | Meaning |
|---|---|---|
| `-format F` | all commands | `auto` (default), `ifs` or `efs`; forces the format instead of detecting it |
| `-image N` | all commands | N-th boot image of an IFS file (1-based, default 1); accepted before the command and after it; for EFS it must be 1 |
| `-raw` | `cat` | EFS only: write the stored bytes of a compressed file instead of the decompressed content (an error for IFS) |
| `-r` | `rm` | remove directories with their contents |
| `-o OUT` | `rm`, `replace` | write the result to OUT instead of editing IMAGE in place |
| `-no-backup` | `rm`, `replace` | do not keep `IMAGE.bak` on in-place edits |

Flags go before positional arguments. Without `-image`, `info` first prints one line per image found (number, offset, end, compression, `stored_size`, filler after it), then the details of the selected one, including the growth slack. Editing commands write the whole file, print the `stored_size` change, the number of reused blocks and the remaining slack; on `ErrNoSpace` nothing is written and an explanatory message is printed.

Without `-o` the image is edited in place through a temporary file and a rename; the previous image stays in `IMAGE.bak`. `extract` rejects paths with `..`, absolute paths and drive letters, and skips symbolic links and devices with a message.

On EFS images `replace` works only when FILE has exactly the stored size of PATH: the content is overwritten in place, the output has the same length, `-o`, `IMAGE.bak` and `-no-backup` behave as for IFS, and the command prints the path, the size and the extents written. A different size, a compressed target, a directory, a symbolic link or a device is an error (exit code 1) and nothing is written. `rm` on EFS fails and writes nothing. For EFS, `info` prints the unit layout (size, data/spare/erased counts, alignment), boot revision, mountpoint, root pointer, entry counts, compressed files, stored and uncompressed bytes, space statistics, omitted entries and trailing bytes. `ls` uses the same columns as for IFS, without the offset; the size of a compressed file is its uncompressed size, followed by a `z` marker. `cat` and `extract` write decompressed content; `extract` skips symbolic links and devices with a message.

Git Bash on Windows: MSYS turns arguments like `/etc/hosts` into a Windows path (`C:/Program Files/Git/etc/hosts`). Write entry paths without the leading slash: `etc/hosts`.

## Graphical manager

`cmd/ifsmanager` is "IFS Manager", a two-pane file manager for IFS images built on [headless-gui](https://github.com/oops1/headless-gui) v4: directory tree and entry list with icons, viewer, extract, replace, delete, selector for multi-image files, free-space indicator, light/dark/system themes, Russian and English UI. It is a separate Go module (its own `go.mod`) and is not part of `go test ./...` at the repository root. See [cmd/ifsmanager/README.md](cmd/ifsmanager/README.md).

![IFS Manager, light theme](docs/img/manager-light.png)

![IFS Manager, dark theme](docs/img/manager-dark.png)

## Development

```
go test ./...
```

The tests are self-contained: synthetic images are built in code (both byte orders, bare imagefs, uncompressed boot image, zlib, gzip, LZO, UCL); no network or external files are needed. Fuzz targets exist for the LZO and UCL decoders.
EFS images are built synthetically too (units, extents, supersede chains, LZO and UCL inflator files); same-size replacement is checked byte by byte against the input.

The GUI module has its own `go.mod` (with a `replace` to the repository root); test it from `cmd/ifsmanager`:

```
cd cmd/ifsmanager
go test ./...
```

Branching follows git-flow: `main` holds releases, `develop` is for integration, work goes into feature branches. CI runs in GitHub Actions. Releases are built from tags `v*`.

## Acknowledgements

The project is inspired by [jtang613/qnx_dumpers](https://github.com/jtang613/qnx_dumpers) and [binwalk-ng/qnx-ifs](https://github.com/binwalk-ng/qnx-ifs). The `ifs` parser started as a Go port of the Rust crate binwalk-ng/qnx-ifs (MIT), and its test vectors are reused.

## Roadmap

EFS: only same-size content replacement is implemented. Delete, growth, new files and recompression need new extent headers, and the header ECC field is not understood yet.

## License

MIT, see [LICENSE](LICENSE).
