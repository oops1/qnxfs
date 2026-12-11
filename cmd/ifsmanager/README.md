**English** | [Русский](README.ru.md)

# IFS Manager

A file manager for QNX IFS images built on [headless-gui](https://github.com/oops1/headless-gui) v4. It is a separate Go module (`github.com/oops1/qnxfs/cmd/ifsmanager`) that uses the [`ifs`](../../README.md) library from this repository.

![IFS Manager, light theme](../../docs/img/manager-light.png)

![IFS Manager, dark theme](../../docs/img/manager-dark.png)

## Features

- Two panes: directory tree and entry list, with icons by file kind: program, library, script, text, boot file, link, device.
- File viewer (text or hex dump), extraction of one file or of the whole tree.
- Replace the content of a file and delete entries, including whole directories. Drop a file onto a list row to replace its content.
- Files with several boot images: pick the image in the pane or in the "Image" menu. Edits made in different images are saved together.
- Free space before the next image is shown in the status bar. If an edit does not fit, the application warns immediately and saving is refused.
- "Image properties": startup and imagefs headers, checksums, list of the images in the file.
- "File properties": type, inode with and without flag bits, recognized content (ELF: bitness, architecture, kind; script: the `#!` line).
- Themes: system, light, dark. The system theme follows the Windows setting live.
- Languages: Russian and English, switched without restart ("View -> Language").

## Running

```
ifsmanager [-lang ru|en] [-theme system|light|dark] [-image N] [-log-level L] [-shot DIR] [image.ifs]
```

| Flag | Meaning |
|---|---|
| `-lang` | UI language; default from settings, otherwise the OS language |
| `-theme` | theme; default from settings, otherwise `system` |
| `-image N` | which image to open in a multi-image file (1-based) |
| `-log-level` | `debug`, `info`, `warn`, `error` |
| `-shot DIR` | render frames to PNG without a window and exit (without a file: on a demo image) |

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
| Alt+Enter | properties of the selected entry |
| Ctrl+I | image properties |

## Settings and log

The theme and language chosen in the menu and the window size are stored in `os.UserConfigDir()/ifsmanager/config.json`; on Windows this is `%APPDATA%\ifsmanager\config.json`:

```json
{ "theme": "dark", "lang": "en", "width": 1280, "height": 800 }
```

If the program was not started from a terminal, the log is written to `ifsmanager.log` in the same directory. Above 1 MiB the file is renamed to `.old` and the log starts anew. From a terminal, the log and the output of `-h` and `-shot` go to the console.

## Building

```
pwsh -File build.ps1            # ifsmanager.exe next to the script
pwsh -File build.ps1 -Arch arm64 -Out ifsmanager-arm64.exe
```

The script builds a GUI application (`-H=windowsgui`), so no console window appears when it is started by double-click. Before the build, `tools/mksyso` writes a `.syso` resource with the icon and manifest; the script removes it afterwards. `go run .` and `go test ./...` work as usual, with a console. The module's `go.mod` contains `replace github.com/oops1/qnxfs => ../..`, so it builds against the library in this repository.
