**English** | [Русский](README.ru.md)

# IFS Manager

A file manager for QNX IFS and EFS images built on [headless-gui](https://github.com/oops1/headless-gui) v4. It is a separate Go module (`github.com/oops1/qnxfs/cmd/ifsmanager`) that uses the [`ifs`](../../ifs) and [`efs`](../../efs) libraries from this repository.

![IFS Manager, light theme](../../docs/img/manager-light.png)

![IFS Manager, dark theme](../../docs/img/manager-dark.png)

## Features

- Two panes: directory tree and entry list, with icons by file kind: program, library, script, text, boot file, link, device. Above the list a path bar with clickable segments; permissions, offsets and inodes are set in a monospace font.
- Without an open image a start screen offers "Open image…" and the recent files; the "Open" button has a drop-down with the same list. On a narrow window the toolbar hides the captions of secondary buttons (the tooltips stay).
- File viewer (text or hex dump), extraction of one file or of the whole tree. Some IFS images hold the same path twice: both entries are listed, and "Extract all" saves the second one as "name (2)" and counts such files in the summary.
- Replace the content of a file and delete entries, including whole directories. Drop a file onto a file row to replace its content. Dropping files or folders onto an empty part of the list, onto a folder row or onto a folder in the tree adds them into that folder; elsewhere a dropped file is opened as an image.
- Files with several boot images: pick the image in the pane or in the "Image" menu. Edits made in different images are saved together.
- Free space before the next image is shown in the status bar. If an edit does not fit, the application warns immediately and saving is refused.
- "Image properties": startup and imagefs headers, the startup reserved fields when they are not zero, the image mark (kind, version, raw word, placement), checksums (startup, imagefs and, for compressed images that carry it, the whole stored image sum), list of the images in the file (with the mark of each marked image).
- Image mark (IFS): some loaders keep a mark - kind and version - in the reserved part of the startup header and boot the first image in flash order whose kind they want (application first, emergency as a fallback). When an image carries a mark, the status bar shows it ("mark: emergency, v26"). "Image → Image mark…" edits it: kind (unmarked / application / emergency; an unknown kind is shown raw and kept unless changed), version (low 28 bits, the loader ignores it) and the whole word in hex, kept in sync both ways. The dialog warns that the kind decides which image starts and that a wrong mark can make the device boot the other image or none; changing the kind asks for confirmation. Only the mark word and the checksum words change; the status line reads "Mark: old → new", the document becomes modified and is saved as usual (Save / Save as, `.bak`). In a file with several images the mark belongs to the selected image. Disabled for bare imagefs (no startup header), read-only images and EFS.
- Boot script (IFS): "Image -> Boot script…" shows the compiled boot script decoded into build-file-like text (one line per record: programs with their environment, arguments and modifiers, `waitfor`, `reopen`, `display_msg`, `procmgr_symlink`; unknown records as hex) in a monospace read-only viewer with the record count in the title, a find field with highlighting and "Find next", and "Show the entry in the image", which selects the script file in the list. The item is disabled with the reason when the image has no boot script or it cannot be decoded. Viewing the script file itself offers a "Decoded view" toggle next to the hex dump. Deleting an entry (or a folder) that the boot script or text scripts refer to shows those references as a warning in the confirmation; nothing is edited automatically.
- Boot program protection (IFS): the boot program (the entry named in the header boot inode or carrying the bootstrap flag, usually the kernel in `proc/boot`) was bound to addresses by mkifs and cannot be re-bound. It is marked with the boot icon in the list; its properties show a "Boot" section with every bound segment (file offset, physical and virtual address, file/memory bytes) and "At its image address" (whether the segments sit at image address + startup size + file offset). Deleting it or the boot script, directly or inside a folder, is refused before the confirmation with the list of protected entries; the boot script properties say "deletion refused". Replacing the boot program shows a notice instead of the ELF mode choice: the file is stored as is and accepted only if it is bound to the same addresses and fits in place. A refusal from the library shows a dialog with the reason (for example the segment address the new file is bound to and the address of the slot) and why it matters; the document stays unchanged. "Image -> Allow boot program edits (expert)" lifts the protection after a confirmation (the image may stop booting); while on, the status bar shows a warning chip. The mode is not saved: it is off on every start and for every opened document. ELF processing of the boot program stays refused even then.
- "File properties": type, inode with and without flag bits, recognized content (ELF: bitness, architecture, kind; script: the `#!` line). For a program in an IFS image a "Program (ELF)" section shows the machine, the type (program or library), "Processed by mkifs" (the inode flag), the data segment (used in place or copied) and whether the page placement rule holds at the file's address (and, for processed files, whether `p_paddr` matches it).
- EFS images (QNX flash filesystem): tree, viewer, extraction, properties. Compressed files (inflator format, LZO or UCL) are decompressed for viewing and extraction.
- EFS editing: replacing a regular file with content of any size (same size on an uncompressed file is rewritten in place; otherwise the existing extents are refilled and growth goes to new extents in free unit gaps), deleting files, symlinks, devices and directories (a non-empty one recursively after a confirmation with the entry count) and "Image → Compact image…": data inside erase units is moved down so that the space of deleted and shrunk data is returned (logical numbers and headers stay). The command is enabled only when there is something to reclaim; the confirmation names the bytes to be regained. A replace that fits only after compaction compacts the image first (the confirmation says so, the status line ends with "with compaction"); if it does not fit even then, the needed, free and reclaimable bytes are shown and the image stays unchanged. A UCL-compressed file is recompressed on replace ("recompressed"); an LZO-compressed file or content that does not shrink is stored uncompressed. Files with superseded extents and other unsupported layouts are refused. Each edit is applied to a copy, re-parsed and must pass the program's own consistency check, otherwise it is discarded and the document stays unchanged. Before the first EFS edit in a run a warning is shown: the result has not been verified on a real device, keep a backup. Images whose headers carry no ECC at all are normal and stay editable; an image with bad header ECC or one failing the consistency check opens read-only (viewing and extraction still work). Save / Save as keep a one-time `.bak` like IFS; after saving the image is re-opened and checked again.
- Adding (EFS and IFS): "Edit → Add files…" (Ins, also a toolbar button; the engine's file dialog picks one file at a time), "Add folder…" (a local folder recursively; symlinks and special files on disk are skipped and counted), "New folder…" (F7) and "New symlink…" (name, then target), also in the context menus of the list and the tree. The target is the folder shown in the list or the folder clicked in the tree. Names are checked first (not empty, not "." or "..", no "/" or NUL, up to 254 bytes). Paths that already exist with the same kind ask once: replace / skip / cancel; a file over a folder or the reverse is refused. The confirmation shows the counts, bytes and the attributes used: times from the files on disk, permissions like same-kind siblings, owner like the parent folder (no attribute editor). "Compress (UCL)" is offered, off by default, only when the image already has compressed files. A batch is all or nothing: it runs as one edit checked once at the end, and on any error (no space even after compaction, name exists, bad name, unsupported layout) the image is restored and the failed item is named. The status line reads "Added: N files, M folders, X bytes; free A → B" (plus symlinks, replaced, skipped, "with compaction"); the first added entry is selected. Big batches show a progress dialog. These commands are disabled for read-only images.
- Renaming and moving (EFS and IFS): "Edit → Rename…" (F2; the prompt is prefilled with the current name, same name rules as "New folder") and "Move…" (F6: a dialog with the folder tree of the image, the current parent preselected, folders inside the moved one disabled, plus an optional new name), also in the context menus of the list and the tree. Files, symlinks, devices and whole folders with their contents can be moved; an existing destination is never overwritten, a folder cannot go into itself and the root cannot move. Folders can also be dragged with the mouse onto another folder in the tree; list rows cannot be dragged (engine limit), use F6 for them. After a move the list stays in the source folder and the status line shows "«old» → «new»" (plus "with compaction" when the image had to be compacted for the new directory entry); after a rename the entry stays selected. If the folder being shown (or one above it) is renamed or moved, the view follows it and the expanded folders in the tree stay expanded.
- IFS editing specifics: adding, new folder, new symlink, rename and move work on IFS images too (the "Compress (UCL)" box is EFS-only). Existing file data never moves: new data goes to the end of the image, and the entry table grows in place or is moved to the end of the image (the status line then adds "(the entry table was moved to the end of the image)"). Folders that exist only implicitly (a path whose parent has no own entry) count as existing. When the files being added (or the new content of a replaced file) include programs (ELF), the confirmation offers "Programs (ELF)": "as is" (stored byte for byte, like mkifs `[+raw]`; the earlier behaviour and the default), "process like mkifs" (only the `QNX_info` and `QNX_usage` sections stay, the rest is zeroed with the file length kept, the physical addresses of the two load segments are set, the file is placed so that its code is page-aligned in the image, the inode gets the mkifs flag bits and copied-data programs the sticky bit; a file that cannot be processed - another machine or byte order, 64-bit, not exactly two load segments, an image without a known address such as a bare imagefs - cancels the whole batch with the reason) or "auto" (suitable programs are processed, the rest are stored as is and listed). The choice is remembered in the settings (`elfMode`). After the operation the status line adds "programs processed: N, stored as is: M", and for the processing modes a dialog lists the files stored as is and offers "Details…" with, per file, the sections removed and kept, the bytes zeroed, whether the data segment is used in place or copied, and the reason a file was stored as is. Whether an unprocessed program runs from the image is not established; nothing was run on hardware in either mode. Renaming and moving rewrite only the entry table: inode numbers stay, so the header boot and script references keep working. Before a rename or move (also by dragging in the tree) the references to the path are looked up in the compiled boot script and in the text scripts of the image; if there are none, the operation runs without an extra dialog. Otherwise the confirmation lists every reference (file, record or line, field, old -> new); bare names and other inexact matches are marked "report only - will not be changed". Exact references - whole path fields and tokens, components of PATH-like lists, procmgr_symlink targets - are rewritten in the boot script with "Update the boot script" (on by default) and in text scripts (shell scripts the boot script starts, files with `#!` or `.sh`/`.ksh`) with "Update text scripts in the image" (off by default, shown only when such references exist). Both choices are remembered (`updateScript`, `updateTextFiles`). The move and the rewrites are one all-or-nothing edit. Afterwards the status line adds "references updated: N, not updated: M" and a dialog offers "Details…" with the full list. Programs that hold paths in their own data are not changed. A batch is all or nothing: it runs as one edit checked once at the end; on any error the document is restored and the failed item is named. In a file with several images the image grows only into the padding before the next image: an edit that would no longer fit is undone at once with the growth since the file on disk, the padding and the shortfall, and the next image is never touched. The status line reads "Added: N files, M folders, X bytes"; the free space before the next image updates in the status bar.
- For EFS the list shows the extent count and the first extent "unit:index" instead of offset and inode; compressed files are marked "compressed" in the type. The status bar shows the space left for new content, "reclaimable: Y" when compaction would return space, "ECC: valid", "ECC: none" (an image without ECC, not an error) or the number of bad header ECCs, and the consistency check result. EFS "Image properties": headers checked, whether headers carry ECC and the valid / bad / without counts, check result, space for new content, bytes reclaimable by compaction, boot record, erase unit summary (data, spare, erased, erase counters), used and free space, extents, skipped entries. EFS "File properties": ctime, stored and uncompressed size, whether compressed and the compression kind, extents.
- Themes: system, light, dark. The system theme follows the Windows setting live.
- Languages: Russian and English, switched without restart ("View -> Language").

## Running

```
ifsmanager [-lang ru|en] [-theme system|light|dark] [-format auto|ifs|efs] [-image N] [-log-level L] [-shot DIR] [-shot-size WxH] [image]
```

| Flag | Meaning |
|---|---|
| `-lang` | UI language; default from settings, otherwise the OS language |
| `-theme` | theme; default from settings, otherwise `system` |
| `-format` | image format: `auto` (default: EFS is recognized by its signature, otherwise IFS), `ifs`, `efs` |
| `-image N` | which image to open in a multi-image file (1-based) |
| `-log-level` | `debug`, `info`, `warn`, `error` |
| `-shot DIR` | render frames to PNG without a window and exit (without a file: on a demo image; with `-format efs`: on a demo EFS image); the two demo images for the start screen frame are written next to the frames |
| `-shot-size WxH` | frame size for `-shot`, e.g. `1000x640`; default 1200x760 |

`-lang` and `-theme` apply to one run and are not written to the settings.

## Keys

| Keys | Action |
|---|---|
| Ctrl+O | open an image |
| Ctrl+S / Ctrl+Shift+S | save / save as |
| Enter | open a directory or view a file |
| Backspace | one level up |
| Ctrl+E / Ctrl+Shift+E | extract the file / extract everything |
| Ctrl+R | replace the file content |
| Del | delete the entry |
| Ins | add a file into the folder shown |
| F7 | new folder |
| F2 | rename the entry |
| F6 | move the entry |
| Alt+Enter | properties of the selected entry |
| Ctrl+I | image properties |

## Settings and log

The theme and language chosen in the menu and the window size are stored in `os.UserConfigDir()/ifsmanager/config.json`; on Windows this is `%APPDATA%\ifsmanager\config.json`:

```json
{
  "theme": "dark", "lang": "en", "width": 1280, "height": 800,
  "lastImageDir": "D:\\images", "lastExtractDir": "D:\\out", "lastReplaceDir": "D:\\src", "lastAddDir": "D:\\new",
  "recent": ["D:\\images\\boot.ifs", "D:\\images\\flash.efs"],
  "elfMode": "raw", "updateScript": true, "updateTextFiles": false
}
```

Every file dialog starts in the folder used last time for its kind: `lastImageDir` (open, save as), `lastExtractDir` (extract file, extract all), `lastReplaceDir` (replace), `lastAddDir` (EFS: add files, add folder). An empty or no longer existing folder is skipped: then the other keys are tried, then the folder of the open image, then the dialog default. `recent` holds up to 8 recently opened or saved images (most recent first, without duplicates; on Windows paths compare case-insensitively); "File -> Recent files" shows those that still exist. Opening from the command line or by dropping a file also updates both. `elfMode` is the last choice for programs (ELF) added to IFS images: `raw` (as is, the default), `process` or `auto`. `updateScript` and `updateTextFiles` are the last states of the reference checkboxes of IFS rename and move (absent: the boot script is updated, text scripts are not).

The open dialog filters: "QNX images" (`.ifs`, `.efs`, `.bin`, `.img`, `.raw`, the default), "IFS images", "EFS images", "All files"; extensions match case-insensitively. "Save as" proposes the extension of the open file.

If the program was not started from a terminal, the log is written to `ifsmanager.log` in the same directory. Above 1 MiB the file is renamed to `.old` and the log starts anew. From a terminal, the log and the output of `-h` and `-shot` go to the console.

## Building

```
pwsh -File build.ps1            # ifsmanager.exe next to the script
pwsh -File build.ps1 -Arch arm64 -Out ifsmanager-arm64.exe
```

The script builds a GUI application (`-H=windowsgui`), so no console window appears when it is started by double-click. Before the build, `tools/mksyso` writes a `.syso` resource with the icon and manifest; the script removes it afterwards. `go run .` and `go test ./...` work as usual, with a console. The module's `go.mod` contains `replace github.com/oops1/qnxfs => ../..`, so it builds against the library in this repository.
