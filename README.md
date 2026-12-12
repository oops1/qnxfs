**English** | [Русский](README.ru.md)

# qnxfs

Go library and command-line tool for parsing and editing QNX IFS (Image File System) firmware images, and for reading and editing QNX EFS (embedded flash filesystem) images.

- `ifs` - parser and editor for QNX IFS images.
- `efs` - parser and editor for QNX EFS (F3S) flash filesystem images.
- `lzo`, `ucl` - pure-Go LZO1X and UCL NRV2B block decoders and encoders.
- `cmd/qnxfs` - command-line tool.
- `cmd/ifsmanager` - graphical image manager ("IFS Manager"), a separate Go module.

The library and the CLI use only the Go standard library (no cgo). The `ifs` and `efs` packages never touch the file system: bytes in, bytes out.

Tested on real-world automotive QNX 6.x images (LZO and UCL).

## Features

- Parses the startup header and the `imagefs` header, follows the dirent chain; both byte orders.
- Compression: none, zlib, gzip, LZO1X and UCL NRV2B (chunked regions).
- Checksums of the startup header and of the image are computed and verified.
- Variants seen in real firmware are accepted by default: non-zero reserved startup header fields (kept raw in `StartupHeader.Zero0` / `Reserved`; `ParseOptions.StrictStartupHeader` and `ParseStartupHeaderStrict` reject them), LZO/UCL blocks that decompress to more than 64 KiB, and bytes after the block chain terminator (zero padding plus a checksum word over the whole stored image, `Image.StoredChecksum`).
- Hostile-input limits (decompressed size, entry count, mountpoint length); mutated and random inputs are covered by tests and must not panic.
- `Editor`: read, delete (files, links, devices, directory trees) and replace files; the image is written back in its original compression.
- Untouched LZO/UCL compressed chunks are reused verbatim, so a small edit changes only a few blocks.
- Data that follows the image in the file is never shifted: the image may grow only into the padding after it (`ErrNoSpace` otherwise), see `Slack`.
- Multi-image containers (for example a flash dump with a main and a backup boot image): `ScanImages`, `OpenEditorAt`.
- LZO1X and UCL NRV2B encoders in pure Go, usable on their own.
- Package `efs`: units, boot info, extents, directory tree, supersede chains, inflator LZO/UCL compressed files. Verified on real-world images of two platforms (alignment 4 and 64, with and without header ECC, UCL-compressed files); deleted and superseded entries and LZO files are covered by synthetic tests only. `efs.OpenEditor`: delete, any-size replace, adding files, directories and symbolic links, rename and move, and compaction; header ECC computed and verified.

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
_, err = ed.MkdirAll("opt/tools", nil)                                  // missing parents too
_, err = ed.AddFile("opt/tools/run.sh", script, &ifs.NewAttrs{Mode: 0o755})
_, err = ed.AddSymlink("opt/tools/sh", "/bin/sh", nil)
err = ed.Rename("opt/tools/run.sh", "start.sh")                         // same directory
err = ed.Move("opt/tools", "usr/tools")                                 // with the subtree
if info.BootFile {
	log.Println("warning: a boot file was replaced")
}
out, err := ed.Bytes() // the whole container: prefix, startup, filesystem, tail
os.WriteFile("boot-new.ifs", out, 0o644)
```

`ed.Image()` is the current parsed view after each edit (read-only). Errors are compared with `errors.Is`: `ifs.ErrNotFound`, `ifs.ErrNotFile`, `ifs.ErrDirNotEmpty`, `ifs.ErrTooLarge`, `ifs.ErrNoSpace`, `ifs.ErrExists`, `ifs.ErrBadName`, `ifs.ErrNotDir`, `ifs.ErrInvalidMove`. Paths are written without a leading `/` (a leading `/` is accepted and stripped). The editor works on copies; the input `[]byte` and `*Image` are not modified.

Other editor methods: `ed.ReadFile(path)`, `ed.Lookup(path)`, `ed.Dirty()`, `ed.StoredSize()` (new `stored_size`), `ed.ReusedChunks()` (how many original LZO/UCL blocks were carried over without recompression), `ed.Slack()` (bytes of padding available for growth before the following data; `bounded == false` if the image ends at the end of the file or is a bare `imagefs`; a negative value means `Bytes()` will return `ErrNoSpace`).

`ed.Batch(fn)` runs many edits as one, like the EFS editor: inside `fn` the methods work as usual and see each other's results, but they write one private copy of the filesystem in place instead of copying it per operation. At the end the image is parsed again and checked once: header references and checksum, every entry the batch did not touch equal to its state before (path after renames, attributes, offset, size, content), every touched entry equal to what its last operation set; a bounded image must still fit (`ErrNoSpace`). If `fn` returns an error or a check fails, bytes, view, `Dirty()` and the mark return to their state before the batch; a failed operation inside `fn` alone undoes nothing. A nested `Batch` just runs its `fn`. Views obtained inside `fn` are valid only until the next operation (outside a batch a view stays valid after later edits). On a 104 MB filesystem one edit takes about 15 ms (one copy); 500 files and 50 directories in a batch take about 0.15 s. `qnxfs add -r` and `rm` with several paths use a batch.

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

### Editing EFS

```go
ed, err := efs.OpenEditor(data) // private copy; data is not modified
if err != nil {
	log.Fatal(err)
}
info, err := ed.Replace("etc/config.txt", newContent) // any size
if err != nil {
	log.Fatal(err) // ErrNoSpace, ErrNotFile, ErrNotFound, ErrUnsupportedLayout, ErrInconsistent
}
fmt.Println(info.OldSize, "->", info.NewSize, "new extents:", info.NewExtents, "units:", info.UnitsTouched)
err = ed.Delete("etc/old.conf")    // file, link, device or empty directory
n, err := ed.DeleteTree("opt/demo") // recursive
_, err = ed.MkdirAll("opt/tools", nil)                                          // missing parents too
_, err = ed.AddFile("opt/tools/run.sh", script, &efs.NewAttrs{Mode: 0o755, Mtime: t}) // ErrExists, ErrBadName, ErrNotDir
_, err = ed.AddSymlink("opt/tools/run", "run.sh", nil)
_, err = ed.Rename("opt/tools/run.sh", "start.sh")   // same directory
_, err = ed.Move("opt/tools", "usr/tools")            // with the subtree; ErrExists, ErrInvalidMove
fmt.Println(ed.Free(), "bytes free,", ed.Reclaimable(), "more after ed.Compact()")
os.WriteFile("flash-new.efs", ed.Bytes(), 0o644)
```

The 32-byte extent headers carry a header ECC (bytes 12..14): three inverted Hamming codes, over bytes 18..23 (offset and size), the `next` pointer and the `super` pointer. The status words are not covered by the ECC. Some images carry no ECC at all: bytes 12..14 are 0xFF in every header (no status or boot flag marks this; it is a property of the whole image, `img.HasECC`). `efs.HeaderECC` computes the ECC, `img.ECCStats()` counts valid, bad and ECC-less headers, `img.VerifyECC()` counts headers that break the image's convention, `img.Check()` runs a strict consistency check (ECC convention, LAST flags, no overlapping text, erased free gaps, no orphans, no shared extents). Edits write headers in the image's convention.

The output image has the length of the input and is meant to be written to flash as a whole. The edits keep the structure that mkefs produces and touch nothing unrelated:

- **Delete** clears one bit in the three status copies of the dirent and of every data extent (allocated -> deleted). Sibling chains stay as they are, as the flash driver leaves them. The space comes back with `Compact`.
- **Replace** with a different size refills the file's existing extents in chain order. Growth goes into new extents in the free gaps of the units (lowest logical unit first; aligned; no larger than the largest data extent mkefs wrote in the image, 16 KiB when there is none; at least 1 KiB unless it is the last piece; one spare header slot stays free in each unit unless the image shows units packed without one); the previous last extent gets its `next` pointer programmed and the previous last header of a unit loses its LAST flag. When the content shrinks, the extent where it ends gets a smaller size, its unused tail is erased (0xFF) and its `next` is cleared, the following extents are marked deleted. File size is the sum of extent sizes, so dirents and stat fields do not change. Same size on an uncompressed file is written in place (`ReplaceSameSize`, text bytes only). A UCL-compressed (inflator) file is recompressed in the same framing (same block size, blocks checked by decompressing them back; the bytes differ from mkefs output, the content does not); LZO-compressed files, and content that does not shrink, are stored uncompressed (`ReplaceInfo.Recompressed`). Plain content that starts with the inflator signature is refused. Not enough free gap space -> `ErrNoSpace` with the needed and available numbers, nothing changed.
- **Compact** (`ed.Compact()`, `ed.Reclaimable()`) regains the space of deleted, shrunk and superseded extents, unit by unit, as the driver's reclaim would leave a unit (without moving it to the spare unit). Logical unit numbers, unit headers and every live header index stay; live text is repacked downwards in its original order and alignment, the moved headers get a new text offset (and ECC byte 12), the regained area is erased (0xFF). A stale header that a directory walk still passes through (a deleted dirent whose `next` links live siblings, an old version with a `super` pointer) keeps its status and pointers but owns no text (size 0). Other stale headers become deleted slots with size 0 and no pointers, or are erased when they follow the last kept header; LAST moves to the new final header. Units with nothing to regain stay byte-identical; a pristine mkefs image is left unchanged. Every file is read back and compared before the result is accepted. `Replace` compacts by itself when the content fits only after compaction (`ReplaceInfo.Compacted`); `ErrNoSpace` reports needed, free and reclaimable bytes.
- Growth and delete only clear bits (as programming flash does). Shrinking rewrites an already programmed size and `next` pointer and erases the tail; flash could not do that without an erase, but the result looks like a fresh mkefs image.
- Every edit is all-or-nothing: the result is re-parsed, must pass `Check()` and must list the same entries (except the edited ones) with the same extents.
- `ed.Batch(fn)` runs many edits as one: inside `fn` the methods work as usual and see each other's results, but the whole-image verification runs once at the end (`Check()`, every untouched entry identical to its state before the batch including content, every written entry holding what its last operation wrote, only cleared bits unless something was rewritten or compacted). If `fn` returns an error or the verification fails, the editor returns to its state before the batch; a failed operation inside `fn` alone undoes nothing. A nested `Batch` just runs its `fn`. Adding 550 small entries to an image with 3700 entries takes about 0.6 s in a batch and 5.4 s one by one. `qnxfs add -r` uses a batch.
- Unit headers, their MD5, ages and erase counters are never touched (the MD5 does not depend on unit content).
- Files with superseded or split extents and XIP extents are refused for resizing (`ErrUnsupportedLayout`); `ReplaceSameSize` still works for them.
- A FIFO has one empty extent of the directory type as its data chain (mkefs writes it so); it is read as an empty node and deleted like a file.
- **Adding** (`AddFile`, `Mkdir`, `MkdirAll`, `AddSymlink`) writes what mkefs writes: a dirent extent (directory type; record size 8, `moves` 0, name length with the NUL, `first`, the name padded to 4 bytes, then the 20-byte stat with mode, uid, gid, mtime, ctime) followed by the data. A file's data is a chain of file extents, an empty file gets one empty file extent, a new directory gets one empty directory-type extent as `first` (as mkefs writes an empty directory), a link's target is stored as file data without a NUL. Extents go into free unit gaps like growth in `Replace` (dirent first, then the data, lowest logical unit first, the image's own extent size, spare slot, alignment and ECC convention). The new entry is linked at the end of the parent's sibling chain: the erased `next` of the newest version of the last sibling is programmed (a deleted last sibling and a placeholder count as siblings), or `first` of the parent's dirent when it is erased. Adding therefore only clears bits, which is verified on every add. A tail whose `next` is not erased (or whose ECC byte for it is not 0xFF) is refused with `ErrUnsupportedLayout`. Names: 1..254 bytes, no `/`, no NUL, not `.` or `..` (`ErrBadName`); a live entry with the same name gives `ErrExists` (a deleted one does not); the parent must be a directory (`ErrNotDir`). Defaults for zero `NewAttrs` fields: mode from the most common permissions of same-kind siblings, else the parent's for a directory, else 0644 / 0755 / 0777 for a file / directory / link; uid, gid, mtime and ctime from the parent directory (the library never reads the clock). `NewAttrs.Compress` stores a file UCL-compressed in the inflator framing (block 8192) if that is smaller. When the entry fits only after compaction the image is compacted first (`AddInfo.Compacted`); otherwise `ErrNoSpace` reports the needed, free and reclaimable bytes. `Check()` also rejects two live entries with the same path.
- **Rename and move** (`Rename`, `Move`; files, links, FIFOs and directories with their subtree) write one new dirent with the new name, the stored `moves` byte and stat bytes copied unchanged and the same `first` pointer, link it at the end of the destination directory's chain like an added entry, and mark only the old dirent deleted. Data extents and children are not copied: on flash nothing points from a child to its parent (a dirent holds only its name, stat and `first`), so the subtree moves with the pointer. The old dirent stays a deleted link in its sibling chain; nothing follows `first` of a deleted dirent (the walk skips it, `Compact` drops its text and keeps the header only as a link), so the shared extents belong to the new dirent alone. Only bits are cleared. A live destination gives `ErrExists`, moving the root or a directory into its own subtree `ErrInvalidMove`, the same path is a no-op. When the new dirent fits only after compaction the image is compacted first (`MoveInfo.Compacted`), otherwise `ErrNoSpace`. `Check()` also rejects two live entries with the same `first` pointer. Each move leaves one header slot behind (the old dirent as a link): 50 renames back and forth cost about 1.3-1.5 KB after compaction in the tests.
- Deleting added entries and compacting does not give all space back: the `next` pointer of an old sibling that was programmed stays, so the deleted dirent it points to stays as a zero-size link header, and the header slots before it in its unit stay as deleted slots (10-15 slots, 350-500 bytes after adding and removing six entries on real images).

**Verified only by this library's own reader and consistency checker, not on hardware - use at your own risk.** Unknowns: what the driver does with the `moves` byte on rename (it is 0 in every real dirent; it is copied unchanged), and whether the driver itself renames by superseding the dirent instead (never seen in real images); where the driver itself links a new entry (the tail is assumed; real chains are in mkefs order, not sorted by name); the name length limit beyond the 8-bit field; the ECC of the `super` pointer is inferred from the structure (real images contain only erased `super` pointers); whether the driver of an ECC-less image accepts headers with ECC (this library never mixes them) is unknown; big-endian images are assumed to use the bytes as stored; how the driver uses the reserved header slot is inferred from mkefs output; the layout after `Compact` (deleted slots of size 0 kept between live headers, links without text) is what this library's reader accepts and is assumed, not observed, to match the driver's own reclaim.

## Editing policy and caveats

The guiding rule is minimal disturbance. Executables in an IFS run in place (XIP) and may be tied to their address, so:

- Data of unmodified files is never moved. `dir_offset` changes only when the dirent table has to move (see Adding below).
- **Delete** cuts the dirent out of the chain, shifting later entries up, and zero-fills the freed tail; `hdr_dir_size` stays as it was. The file data is zeroed unless the same extent is used by another remaining file.
- **Replace**: if the new content fits into the old extent (up to the next occupied extent or the trailer) and the extent is not shared, it is written in place and the rest of the old size is zeroed. The last extent of the image may grow in place. Otherwise the content is appended to the end of the image (4096 alignment if the old file sat on a page boundary, otherwise 4), the old extent is zeroed, and `image_size` grows. Empty content is always written in place with size 0. The path, `mtime` and dirent size are kept.
- **Boot files**: if the inode of the replaced file is `boot_ino` or `script_ino`, `ReplaceInfo.BootFile` is true. The boot program and the script are guarded (see "Boot program" below); other XIP executables linked for a fixed address are not, and moving them can make the image unbootable.
- **Startup header** is edited in its own byte order: `stored_size` is recomputed; `imagefs_size` (if it was non-zero) changes by the same amount as the length of the decompressed filesystem region; when the filesystem grows, `ram_size` grows by the same amount (it is never decreased).
- **Checksums**: the image trailer is always recomputed after an edit (even if it was wrong in the original). The startup trailer is recomputed only if it was valid in the original; otherwise its bytes are left as they were.
- **Compression** is preserved: zlib (best compression) or gzip if the original used gzip framing; LZO and UCL as a chain of blocks `[length u16 BE][block]...[0]`, each block decompressing to at most 64 KiB; if a compressed block does not fit in a u16, the input piece is split in half. Every block is verified by decompressing it back. Bytes after the chain terminator are kept; a whole-image checksum trailer there is re-padded and recomputed if it was valid. A zlib/gzip stream is recompressed as a whole and will not match the original byte for byte, only the content matches.
- **LZO/UCL chunk reuse**: on open the editor remembers the original chain: for each block its compressed bytes and the range of the decompressed region it produced. In `Bytes()` a block whose range lies entirely inside the new region and whose bytes are unchanged is copied as is; only the gaps between such blocks are recompressed. The project's compressor is about 2% weaker than the stock one (lzo1x_999), but an edit of one file changes only a few blocks: the one holding the file, the dirent block (if changed) and the last block, which holds the image trailer and changes on every edit. Blocks are tied to their position: if data shifted (an appended tail, image growth), those blocks are simply recompressed. If block-wise decompression does not match the region, reuse is disabled and the region is recompressed as a whole. The result is deterministic.
- **Data after the image is not shifted.** If something follows the boot image's `stored_size` (often the next image at a fixed flash address), the file length does not change: the image can grow only into the leading filler (`0xFF` or `0x00`) after it, otherwise `Bytes()` returns `ErrNoSpace` with "needed / available" numbers. When the image shrinks, the difference is filled with the same filler (or `0xFF` if there was none). An image that ends at the end of the file can grow and shrink freely. For a bare `imagefs`, everything after `image_size` is still shifted along with the growth.
- Container bytes before the startup header, data after the image (subject to the rule above), and filesystem-region bytes before the `imagefs` header and after `image_size` are preserved as is.
- An unmodified editor (`Dirty() == false`) returns exactly the original bytes from `Bytes()`.
- **EFS** edits keep the file length and the mkefs layout; see "Editing EFS" above. Untested on hardware.
- **Adding** (`AddFile`, `Mkdir`, `MkdirAll`, `AddSymlink`). mkifs writes the table in build-file order, not sorted, and does not write a dirent for every directory (many paths in real images have none); the editor appends the new dirent at the end of the chain and treats a directory implied by other paths as existing. The table grows in place while it fits before the first file data after it (`hdr_dir_size` grows with it). Otherwise the whole table is moved to the end of the image, with spare room of half its size (at most `RelocReserve`, 4 KiB), and `dir_offset`/`hdr_dir_size` point there; the old place is zeroed and no file data moves (`AddInfo.Relocated`, `AddInfo.DirentGrowth`). Later adds use the spare room; `Delete` compacts the table, so its room is reused too. File data is appended at the end of the image: 4-byte aligned, raw ELF files at the same offset within a 4 KiB page as most ELF files of the image (processed ones as described below). Inode number: the largest one in the image (without the flag bits) plus one; flag bits are set only by ELF processing. Symlink targets live in the dirent. Defaults for zero `NewAttrs` fields: mode from the most common permissions of the same kind (for files: ELF or not) in the directory, else in the image, else 0644 / 0755 (ELF file, directory) / 0777 (link); uid, gid and mtime from the nearest directory that has a dirent, else the most common mtime (the library never reads the clock). Names: no `/`, no NUL, not `.` or `..`, a dirent below 64 KiB (`ErrBadName`); an existing path, also an implied directory, gives `ErrExists` (images with duplicate paths exist; the editor never creates one); the parent must exist (`ErrNotFound`) and be a directory (`ErrNotDir`). By default content is stored as given, like mkifs `[+raw]`; see ELF processing below. Failed operations leave the editor unchanged.
- **ELF processing** (`NewAttrs.ELF`, `ReplaceWith`, `ProcessELF`). `ELFRaw` (the zero value, so existing callers are unchanged) stores content as given; `ELFProcess` prepares an ELF32 executable or shared library the way mkifs prepared every ordinary ELF file in the sample images, or fails; `ELFAuto` does that when it can and stores the file raw otherwise, with the reason in `AddInfo.ELF` / `ReplaceInfo.ELF`. What it does, each step checked on all 685 ELF files of five real images from two platforms (ARM and SH-4): sections other than `QNX_info` and `QNX_usage` are dropped; when one of those exists, a new section table (null, kept sections in reverse input order, `.shstrtab`) and their data follow the end of the program headers' data (headers with `p_flags` 0 do not count), else the section fields of the ELF header are zeroed; everything after that is zeroed and the file keeps its length; the file is placed so that its physical address minus `p_offset` of the text segment equals `p_vaddr` modulo 4 KiB; text `p_paddr` becomes the address of the segment in the image, data `p_paddr` too when the data segment is used in place (shared libraries) and 0 when it is copied (executables; `ELFOptions.Data` overrides); the inode gets `InoProcessed` (and `InoDataInPlace` for in-place data), and copied-data files get the sticky mode bit. The address of the image comes from the processed ELF files already in it, else from `image_paddr + startup_size`; the machine from the startup header, else the majority of ELF files. Refused (`ErrELFUnsupported`, `ErrNotELF`): non-ELF, 64-bit, another machine or byte order, types other than executable and shared object, anything but exactly two loadable segments, headers outside the file, and images without a startup header and without processed ELF files. Processing is idempotent: all 685 files already in the images come out byte-identical. The original inputs of those images were not available, so byte-identical output from an unprocessed file is not proven. Not done: no relocation or linking (bootstrap executables and procnto, `InoBootstrap`, are out of scope), non-load program headers are left as they are (their `p_paddr` follows no rule in the samples), symlinks get no flag bits. Whether an unprocessed ELF also runs from an image is not known; nothing here was run on hardware.
- **Rename and Move** rewrite the path of the entry and of everything below it (dirents hold full paths); file data, offsets, inode numbers, mode, owner and mtime stay. The table grows or moves by the rule above. The new parent must exist and be a directory; the root, a move into its own subtree (`ErrInvalidMove`) and an existing destination (`ErrExists`) are refused; the same path is a no-op. With duplicate paths only the first entry moves, as `Lookup` finds it. `boot_ino` and `script_ino` refer to inodes, so renaming those entries keeps the header right. The boot script and binaries refer to paths as text. Plain `Rename`/`Move` still do not touch them; `RenameEx`/`MoveEx` can (below).
- **Boot script** (`Editor.Script`, `ParseScript`, `Script.Bytes`). mkifs compiles the build file's script into the file named by `script_ino` (usually `proc/boot/.script`). Format, decoded completely on four real scripts of two platforms (125 records, byte-exact round trip): each record is a size (low, high byte; includes padding), a type, a spare byte (0 in all samples), type fields, NUL-terminated strings and zero padding to 4 bytes; a zero size word ends the list. Types: 0 external command (cpu, flags, two extsched bytes, policy, priority, argc, envc; then the program path or bare name, argv with argv[0], environment), 1 `waitfor` and 2 `reopen` (16-bit poll count, low byte first, then a path; shown as seconds at ten polls per second, inferred from the common value 50), 3 display message, 4 `procmgr_symlink` (existing path, then the new name; a relative existing path is relative to the new name's directory), 5 adaptive partition (not in the samples, kept opaque). Flags seen: 0x02 session, 0x04 scheduling set, 0x20 background; 0x01, 0x08 and 0x40 follow the QNX header. All fields are bytes or explicit low/high pairs, so byte order does not matter. A record that does not re-encode to its own bytes (unknown type, odd padding, wrong counts) is kept opaque, so `Bytes` always returns the input. `Script.String` and `qnxfs script` show it like a build file.
- **Path references** (`FindPathRefs`, `RenameEx`, `MoveEx`, `RenameOptions{UpdateScript, UpdateTextFiles, DryRun}`, `PathRef`). An entry's runtime path is the mountpoint plus its path. A reference is exact when a whole path field (program, `waitfor`/`reopen` path, symlink target after resolving) or a whole token of an argument, environment value or text line equals that path or starts with it plus `/`; tokens are split at whitespace, quotes and `: = , ;`, so PATH-like lists match component by component. Exact references are rewritten in place of the token, relative symlink targets keep their form. Bare names are listed with `Exact` false and never rewritten: a command name or argv[0] equal to a renamed file's name, a bare command found in a renamed directory (it may be found through PATH), and a symlink's new name under the old path. Text scripts: files without NUL bytes, at most 1 MiB, not processed ELF, that start with `#!`, end in `.sh` or `.ksh`, or are the first non-option argument of `sh`, `ksh`, `esh`, `fesh` or `bash` in the boot script; lines keep their endings. Binaries are never changed. The move, the re-encoded script (changed records only; it may grow or shrink, stored through `Replace`, `script_ino` stays) and the text files are one batch: any failure, for example a record over 64 KiB, restores everything. `DryRun` runs the batch and undoes it. Renaming the script or a parent of it is allowed. Paths the script names that are not image paths (for example links made at run time) are not matched.
- **Boot program** (`ErrBootEntry`, `AllowBootEdits`, `IsBootEntry`, `BootEntries`, `BootSlots`). The boot program (procnto) is the entry listed in `boot_ino` or flagged `InoBootstrap`. mkifs links it to the address its data has in the image (segment `p_paddr` = `image_paddr + startup_size` + data offset + `p_offset`, checked on ten real images); nothing here can re-bind it, so the editor guards it. `Replace` accepts only a file that stays in place (fits the slot) and is bound to the same addresses: same machine, class and byte order, same number of program headers, same `p_offset`, `p_vaddr` and `p_paddr` of every loadable segment; a non-ELF boot entry may only be replaced in place by a file not larger. ELF processing never touches it: `ELFAuto` stores it raw (reason "bootstrap executable"), `ELFProcess` fails. `Delete` and `DeleteTree` refuse it and the boot script (`script_ino`); inside `Batch` the whole batch is undone. Renaming and moving them is allowed: data, ino and `boot_ino` stay. After every edit the editor checks that each boot entry kept its (decompressed) offset and inode flags, else the edit is undone. Errors wrap `ErrBootEntry` with the reason ("would move", "bound to …, slot is …", "not an ELF file"). `AllowBootEdits(true)` (CLI `-force-boot`) restores the unguarded behaviour for experts, except ELF processing. `qnxfs info` shows the boot program and its bound addresses. A boot program taken from another image of the same build is bound elsewhere and is refused. `DeleteTree` also removes a directory implied only by its entries' paths (no dirent of its own).
- **Unknowns**: in every image seen, `dir_offset` is the same constant right after the header, so it is not shown by real images that the boot code honours a moved table (the header field exists for that, and this library, like other parsers, follows it). After deleting added entries the appended space and a moved table stay in the image (zeros; they compress to almost nothing).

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

## Image mark

Some platforms' boot loaders keep an image mark - kind and version - in the reserved part of the startup header. The mark word sits at offset 68 when the u16 at offset 64 is `0x8000`, otherwise in `zero[0]` at offset 52 (the older placement). The top four bits are the kind: `0` unmarked, `1` application, `3` emergency; such a loader scans the flash and starts the first image of the kind it wants, falling back to an emergency image. The low 28 bits are kept as a version; the loader does not compare them.

```go
m, ok := img.Startup.Mark()        // ok is false for a plain image (mark 0)
fmt.Println(m.Kind(), m.Version()) // emergency 24
next, _ := ifs.NewMark(ifs.MarkApplication, m.Version())
ed.SetMark(next)                   // or ed.SetMark(ifs.Mark(0x10000018))
out, _ := ed.Bytes()
```

`SetMark` changes only the mark word; the startup checksum (if it was valid) is recomputed, and so is a whole-image checksum trailer, which in practice keeps its value. Unknown kinds and bits are preserved. Other edits keep the mark. Changing the kind changes which image the loader picks: marking the main image as emergency or the emergency one as application can make the device start a different image.

## Command-line tool

```
qnxfs info    IMAGE                      headers, compression, checksums, slack, counts
qnxfs ls      IMAGE                      mode, uid/gid, size, offset, path (link -> target)
qnxfs cat     [-raw] IMAGE PATH          file content to stdout
qnxfs extract IMAGE DIR                  regular files and directories into DIR
qnxfs rm      [-r] [-force-boot] [-o OUT] IMAGE PATH...   delete (EFS: marked deleted)
qnxfs replace [-elf E] [-force-boot] [-o OUT] IMAGE PATH FILE   replace PATH content with a local file
qnxfs mark    [-kind K] [-version N] [-raw W] [-o OUT] IMAGE   print or set the image mark (IFS only)
qnxfs compact [-o OUT] IMAGE             regain space of deleted extents (EFS only)
qnxfs add     [-r] [-z] [-elf E] [-force-boot] [-mode M] [-uid N] [-gid N] [-o OUT] IMAGE DEST LOCAL   add a file or a tree
qnxfs mkdir   [-p] [-mode M] [-uid N] [-gid N] [-o OUT] IMAGE PATH              create a directory
qnxfs mv      [-script] [-text] [-n] [-force-boot] [-o OUT] IMAGE SRC DST   rename or move an entry with its subtree
qnxfs script  IMAGE                      print the boot script like a build file (IFS only)
```

The format is detected from the content: an EFS flash filesystem is read as EFS, anything else as IFS.

| Flag | Applies to | Meaning |
|---|---|---|
| `-format F` | all commands | `auto` (default), `ifs` or `efs`; forces the format instead of detecting it |
| `-image N` | all commands | N-th boot image of an IFS file (1-based, default 1); accepted before the command and after it; for EFS it must be 1 |
| `-raw` | `cat` | EFS only: write the stored bytes of a compressed file instead of the decompressed content (an error for IFS) |
| `-r` | `rm`, `add` | `rm`: remove directories with their contents; `add`: LOCAL is a directory, its files and directories are added below DEST (other entries are skipped with a message) |
| `-p` | `mkdir` | create missing parents; an existing directory is not an error |
| `-mode M`, `-uid N`, `-gid N` | `add`, `mkdir` | octal permission bits, owner and group of the new entries (default: like the siblings and the parent, see "Editing EFS") |
| `-z` | `add` | EFS only: store files UCL-compressed when that is smaller (an error for IFS, which is compressed as a whole) |
| `-elf E` | `add`, `replace` | IFS only: `raw` (default) stores ELF files as given, `process` prepares them like mkifs or fails, `auto` processes those it can |
| `-script`, `-text`, `-n` | `mv` | IFS only: rewrite references to SRC in the boot script, in text scripts; `-n` lists them and writes nothing |
| `-force-boot` | `rm`, `replace`, `add`, `mv` | IFS only: allow moving, re-binding or deleting the boot program and deleting the boot script (ELF processing of the boot program stays refused) |
| `-kind K`, `-version N`, `-raw W` | `mark` | set the mark kind (`application`, `emergency`, `none`; the version is kept), the version (the kind is kept) or the whole word; without them `mark` only prints |
| `-o OUT` | `rm`, `replace`, `mark`, `compact`, `add`, `mkdir`, `mv` | write the result to OUT instead of editing IMAGE in place |
| `-no-backup` | `rm`, `replace`, `mark`, `compact`, `add`, `mkdir`, `mv` | do not keep `IMAGE.bak` on in-place edits |

Flags go before positional arguments. Without `-image`, `info` first prints one line per image found (number, offset, end, compression, `stored_size`, filler after it), then the details of the selected one, including the growth slack. Editing commands write the whole file, print the `stored_size` change, the number of reused blocks and the remaining slack; on `ErrNoSpace` nothing is written and an explanatory message is printed.

Without `-o` the image is edited in place through a temporary file and a rename; the previous image stays in `IMAGE.bak`. `extract` rejects paths with `..`, absolute paths and drive letters, and skips symbolic links and devices with a message.

On EFS images `rm` (`-r` for trees) and `replace` (any size) edit as described in "Editing EFS"; the output has the same length, `-o`, `IMAGE.bak` and `-no-backup` behave as for IFS. `replace` prints the old and new size, new and freed extents and touched units (same size: the extents written in place); it says when it compacted the image first. `compact` prints the units rewritten, the bytes regained and the free space before and after; with nothing to regain it writes nothing; on IFS it is an error. `add` copies a local file with its modification time (`-r`: a tree; the whole tree is added or nothing is written) and prints the new extents and units; `mkdir` creates a directory with the parent's times. `mv` works like `mv`: if DST is an existing directory, SRC goes into it under its own name, otherwise DST is the new path. All of them print the free and reclaimable space left. The result is re-checked before it is written. Not enough space, a directory, a symbolic link, a device or a non-empty directory without `-r` is an error (exit code 1) and nothing is written. For EFS, `info` prints the unit layout (size, data/spare/erased counts, alignment), boot revision, mountpoint, root pointer, entry counts, compressed files, stored and uncompressed bytes, space statistics, header ECC (valid, bad and without ECC), consistency check, free and reclaimable space for content, omitted entries and trailing bytes. `ls` uses the same columns as for IFS, without the offset; the size of a compressed file is its uncompressed size, followed by a `z` marker. `cat` and `extract` write decompressed content; `extract` skips symbolic links and devices with a message.

On IFS images `add`, `mkdir` and `mv` edit the selected image (`-image N`) as described in "Editing policy and caveats"; they print the new inode number and data offset and whether the dirent table was moved, then the `stored_size` change and slack like the other commands, and `add` reminds that boot scripts are not updated. `mv` lists boot script and text script references to SRC as a warning (count and the first five); `-script` and `-text` rewrite them in the same edit and list each one, `-n` lists all and writes nothing. `qnxfs script IMAGE` prints the decoded boot script. `add -elf raw|process|auto` and `replace -elf …` select ELF processing (default `raw`); each processed file gets an `elf PATH: processed …` line on stderr (sections removed, kept, bytes zeroed, text address, data copied or in place), and with `auto` each ELF file stored raw gets the reason. `add -r` adds the whole tree or nothing.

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
EFS images are built synthetically too (units, extents, supersede chains, LZO and UCL inflator files); edits are checked against an in-memory model with random operations, byte changes against the input, and the header ECC against real header vectors; images without ECC, alignment 4, FIFO nodes, UCL recompression and adding entries (including a 320-operation random run per layout) are covered as well.

The GUI module has its own `go.mod` (with a `replace` to the repository root); test it from `cmd/ifsmanager`:

```
cd cmd/ifsmanager
go test ./...
```

Branching follows git-flow: `main` holds releases, `develop` is for integration, work goes into feature branches. CI runs in GitHub Actions. Releases are built from tags `v*`.

## Acknowledgements

The project is inspired by [jtang613/qnx_dumpers](https://github.com/jtang613/qnx_dumpers) and [binwalk-ng/qnx-ifs](https://github.com/binwalk-ng/qnx-ifs). The `ifs` parser started as a Go port of the Rust crate binwalk-ng/qnx-ifs (MIT), and its test vectors are reused.

## Roadmap

IFS: relocation and linking of bootstrap executables, rewriting bare command names and paths inside binaries, shrinking the image after deletes and moving a relocated dirent table back are not implemented. Edits are not verified on hardware.

EFS: moving extents between units (a full reclaim through the spare unit), devices and FIFOs as new entries and LZO recompression are not implemented.

## License

MIT, see [LICENSE](LICENSE).
