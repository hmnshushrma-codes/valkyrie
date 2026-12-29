# Security policy

## Reporting a vulnerability

Please report security problems privately through GitHub:
**Security → Report a vulnerability** on this repository
(GitHub private vulnerability reporting). Please don't open a public issue,
pull request or discussion for a security problem.

Useful details to include: the Valkyrie version (`valkyrie --version`), your
OS, the file system involved, and steps to reproduce. Use test folders, not
your real files. We'll reply in the report thread, agree a fix and a
disclosure date with you, and credit you if you'd like.

Valkyrie is maintained by volunteers, and only the latest release gets fixes.

## What Valkyrie protects

Valkyrie's job is to never lose or damage your files. The promises in the
[README](README.md#what-it-promises) are security properties: a way to make
Valkyrie delete, overwrite or modify a source file, overwrite an existing
destination file, write outside the destination folder, or undo a file it did
not create is a vulnerability.

## Threat model for `valkyrie serve`

The browser app is a local web server. The main threats are other websites
open in your browser, and other users or programs on the same computer.

- **Loopback only.** The server listens on `127.0.0.1` on a random port. It is
  not reachable from other computers.
- **Session token.** Every API request needs a random 256-bit token sent as
  `Authorization: Bearer`. Cookies are never used, so a forged cross-site
  request carries no credentials.
- **One-time links.** The browser gets the token by exchanging a single-use
  code from the link Valkyrie prints. The code expires after 2 minutes, is in
  the URL fragment (never sent to a server or logged), and failed attempts are
  rate-limited.
- **DNS rebinding.** A hostile site can point its own domain at `127.0.0.1`.
  The server refuses any request whose `Host` is not `127.0.0.1:PORT` or
  `localhost:PORT`, so such a page can't reach the API, even without a token.
- **Cross-site requests.** A request whose `Origin` is not the server itself, or
  whose `Sec-Fetch-Site` is `cross-site`, is refused. There are no CORS headers,
  so other sites can't read responses.
- **Browser hardening.** Pages are served with a `default-src 'self'` Content
  Security Policy, `X-Frame-Options: DENY`, `nosniff`, `no-referrer` and
  cross-origin isolation headers.
- **The client is not trusted.** The browser sends only plan row ids and choices.
  The server applies the plan it generated itself, and checks every source and
  destination path against the chosen roots again. Folder listing returns
  folder names only, never file contents.
- **Token file.** `--token-file` writes the token for API tools. The file name
  must end in `.valkyrie-token`, and the file is deleted when the server stops.
  On Unix it is created with mode `0600`; on Windows with an access list that
  allows only your user. After creating it, Valkyrie reads the permissions back
  and refuses to start if the file is readable by anyone else.

Anything already running as your user account can read your files anyway, so
it is out of scope. So is anyone with administrator or root access.

## Known limits

- **Exclusive-create fallback.** The never-overwrite guarantee uses the OS's
  atomic no-replace rename. On file systems without it, such as some SMB, NFS
  and FUSE mounts, Valkyrie creates the final name with exclusive create
  (`O_EXCL`) and then writes into it. A program creating the same name at the
  same moment still can't be overwritten. But on NFS servers that don't honour
  exclusive create, two writers can collide, and an interrupted copy can leave
  a partial file under its final name. That file is in the journal, and
  `undo` removes it.
- **Folder swaps during a run.** Paths are checked before copying, but on most
  operating systems a folder can't be locked open. A program running as you
  that replaces a destination sub-folder with a symlink between the check and
  the copy could redirect a write. Valkyrie still never overwrites an existing
  file.
- **Network drives (SMB/NFS).** They have not been tested in CI. Rename,
  locking and free-space reporting vary by server.
- **Token file on FAT and exFAT.** These drives store no permissions, so
  Valkyrie refuses to write a token file on them. Put the token file on your
  system drive.
- **Shared computers.** The token is in memory and, with `--token-file`, in that
  file. Another user who is an administrator, or who can read your memory, can
  read it.
- **Browser extensions** run inside the page and can read the session token.
  The token is kept in `sessionStorage`, so it is gone when you close the tab.
