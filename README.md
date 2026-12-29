# Valkyrie

Valkyrie copies files from a messy folder, such as Downloads, an old laptop
backup, a shared drive, a phone or a camera card, into a tidy, sorted folder. It shows you the full plan
first and copies nothing until you approve it. It never changes, moves or
deletes your originals.

It runs entirely on your computer: no account, no cloud, no network access.
It works on Linux, macOS and Windows, from the command line or in your browser.

Project page: <https://hmnshushrma-codes.github.io/valkyrie/>

## What it promises

1. **Scanning only reads.** Looking at your files never changes them.
2. **It only copies.** Your source files are never deleted, moved or modified.
3. **It never overwrites.** If a name is taken, the copy becomes `photo (2).jpg`.
   Names are compared ignoring case, so `Photo.JPG` and `photo.jpg` clash.
4. **Every copy is checked.** Each file is copied to a temporary name, its
   SHA-256 is compared with the original, and only then is it renamed into
   place, in a way that cannot replace an existing file.
5. **It refuses risky folder choices.** The source and destination must not be
   the same folder or inside one another, even through symlinks. Symlinks are
   never followed while scanning.
6. **It checks space first.** Valkyrie stops before copying if the destination
   is too small, and warns about files of 4 GB or more on FAT32 drives.
7. **Bundles stay whole.** `.app`, `.photoslibrary`, `.git` and `node_modules`
   folders are skipped, or copied whole if you choose. They are never split up.
8. **Runs can resume and be undone.** A journal records every file a run
   created. An interrupted run picks up where it stopped. `undo` removes only
   files from that journal that still match their recorded hash, so a file
   you edited afterwards is kept.
9. **Plans are checked before use.** When applying a plan, every source must be
   inside the source folder and every destination inside the destination folder.
10. **The browser app is private to you.** It listens on `127.0.0.1` only and
    needs a random per-session token. Requests from other websites are refused.
    See [SECURITY.md](SECURITY.md).

## Install

There are no published downloads yet. Build from source:

You need [Go](https://go.dev/dl/) (the version in `go.mod` or newer) and
[Node.js](https://nodejs.org/) 22.12 or newer (`web/.nvmrc` has the version CI uses).

```sh
git clone https://github.com/hmnshushrma-codes/valkyrie.git
cd valkyrie
make build            # builds the web UI, then ./valkyrie (no C compiler needed)
./valkyrie --version
```

`make release` cross-compiles archives for Linux, macOS and Windows on amd64
and arm64 into `dist-release/`, with a `SHA256SUMS` file. Builds are
reproducible: `make release-check` builds twice and compares the files.

## Quick start: in your browser

```sh
./valkyrie serve
```

Valkyrie opens your browser with a one-time link. Then:

1. **Folders:** pick where the files are and where the sorted copies go.
2. **Rules:** choose a folder layout and any rules of your own.
3. **Review:** see every file and where it will go. Untick anything you want
   to leave out, or change a file's category. Valkyrie can remember the change
   for next time.
4. **Copy:** confirm, then watch progress. You can stop at any point.
5. **Done:** check the result, or undo the whole run.

The **Memory** screen lists past runs (resume or undo them) and the rules
Valkyrie has learned from your corrections.

If the link expires, press Enter in the terminal for a new one. Press Ctrl-C to
stop the server.

## Quick start: command line

```sh
# 1. Plan. Writes a manifest you can open in any spreadsheet. Copies nothing.
./valkyrie scan --source ~/Downloads --dest ~/Sorted --out plan.csv

# 2. Review plan.csv. Change "copy" to "skip" on any row you want left out.

# 3. Copy. Asks for confirmation unless you pass --yes.
./valkyrie apply --manifest plan.csv --source ~/Downloads --dest ~/Sorted

# Interrupted? Run the same apply again to resume.
# Changed your mind?
./valkyrie undo            # lists runs
./valkyrie undo --run ID   # removes that run's copies (only unchanged ones)
```

Run `./valkyrie --help` for every command.

## Rules

Without a rules file, Valkyrie sorts by file type into `{category}/{year}/{month}`.
It knows about 200 extensions in these categories: Images, Raw photos, Videos,
Audio, Documents, Spreadsheets, Presentations, eBooks, Archives, Installers,
Code, Design, Fonts, 3D models and Others. A file with no extension or an
unknown one is identified by its first few bytes; if that says nothing, it goes
to Others. The app's Help page lists every extension.

Dates come from the file itself when it has one: when a photo was taken, when a
video was recorded, or when a PDF or Office document was created. Otherwise
Valkyrie uses the file's modification time.

To change this, save a `rules.yaml` in Valkyrie's data folder, or pass
`--rules FILE` to `scan`. The browser app edits the same file and keeps the
previous version as `rules.yaml.bak`. See
[`valkyrie.example.yaml`](valkyrie.example.yaml) for every option:

```yaml
pattern: "{category}/{year}/{month}"   # or "{category}", "{category}/{year}", "{year}/{month}/{category}"
duplicates: skip                       # identical files are copied once
bundles: skip                          # or copy_whole
video_time: utc                        # or local, for cameras that write local time
lrf: with_video                        # camera/drone .lrf previews: or proxies, leave
rules:
  - match: { glob: "Invoice*" }
    category: Invoices
  - match: { glob: "Screen Shot*" }
    category: Screenshots
```

## Where Valkyrie keeps its data

Run journals, saved plans, your rules and the Memory database are kept in:

| OS      | Folder                                         |
| ------- | ---------------------------------------------- |
| Linux   | `$XDG_CONFIG_HOME/valkyrie` or `~/.config/valkyrie` |
| macOS   | `~/Library/Application Support/valkyrie`       |
| Windows | `%AppData%\valkyrie`                           |

Set `VALKYRIE_HOME` to use another folder.

## Platform notes

- **Never overwriting** uses the OS's own no-replace rename: `renameat2` on
  Linux, `renamex_np` on macOS and `MoveFileEx` on Windows. Where a drive
  doesn't support it, such as some network and FUSE file systems, Valkyrie uses
  exclusive file creation instead, which is safe against other programs
  writing the same name but not against every network race. See
  [SECURITY.md](SECURITY.md).
- **FAT32 and exFAT** (most camera cards and many USB sticks) work as
  destinations. FAT32 cannot hold files of 4 GB or more, and Valkyrie warns you
  before copying. These drives keep no file permissions, so `serve
  --token-file` refuses to write a token file on them.
- **Windows:** the token file gets an access list that allows only your user.
  Paths longer than 260 characters have not been tested.
- **Only one copy or undo runs at a time**, across all Valkyrie windows and
  terminals, using an OS file lock.

## Limits

- Copy only. Moving files, NAS or SFTP transfer, and AI-based sorting are not
  part of v1.
- Identical files are detected by SHA-256 and copied once. Similar photos are
  not detected.
- Very large libraries (terabytes, millions of files) have not been tested.

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md) to build and test, and
[SECURITY.md](SECURITY.md) to report a vulnerability privately.

## Licence

[Apache License 2.0](LICENSE). The guide voice clips were generated with Orpheus TTS, built on
Llama 3.2; see [NOTICE](NOTICE).
