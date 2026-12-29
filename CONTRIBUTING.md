# Contributing to Valkyrie

Thank you for helping. Valkyrie handles people's only copies of their photos
and documents, so the safety promises in the [README](README.md#what-it-promises)
come before every feature. A change that could break one of them needs a test
that proves it doesn't.

## Setup

You need Go (the version in `go.mod` or newer), Node.js 22.12 or newer, and
`make`. No C compiler is needed to build; the Go race detector (`make test`)
needs one.

```sh
make ui        # npm ci in web/, then builds the UI into internal/webui/dist
make build     # ui, then ./valkyrie
```

For UI work, run the Go server and the Vite dev server side by side:

```sh
./valkyrie serve --port 8787 --no-open --token-file dev.valkyrie-token
cd web && VALKYRIE_API=http://127.0.0.1:8787 npm run dev
```

The Vite proxy rewrites the Origin header of the dev page only. Don't relax the
server's Host or Origin checks to make development easier. See
[docs/API.md](docs/API.md#web-ui-development).

## Make targets

| Target               | What it does |
| -------------------- | ------------ |
| `make test`          | `go vet`, Go tests with `-race`, API type check, `tsc`, Vitest |
| `make e2e`           | Playwright against a real binary built with `-tags e2e` (Chromium) |
| `make e2e-all`       | The same in Chromium, Firefox and WebKit |
| `make check`         | `test` and `e2e` |
| `make api`           | Regenerates `web/src/api/schema.d.ts` from `api/openapi.yaml` |
| `make release`       | Cross-compiled archives and `SHA256SUMS` in `dist-release/` |
| `make release-check` | Builds twice and checks the archives are identical |
| `make smoke`         | Runs this machine's release binary once (`--version`, one `serve`) |
| `make volumes-macos` | Copy, crash, resume, undo and token-file tests on FAT32 and exFAT disk images (macOS) |

CI runs all of this on Linux, macOS and Windows; see `.github/workflows/ci.yml`.
On Linux, `tools/ci/volumes-linux.sh` makes the FAT32 and exFAT images (it
needs `sudo` to mount them).

## Tests use temporary folders only

Tests must never touch real drives or your real Valkyrie data.

- Go tests use `t.TempDir()` and set `VALKYRIE_HOME` to a temporary folder.
- End-to-end tests build a fresh binary into a temp folder, give it its own
  `VALKYRIE_HOME`, and replace the drive list with temp folders
  (`VALKYRIE_E2E_DRIVES`, only in `-tags e2e` builds). They block every request
  that isn't to the local server.
- Disk-image tests run only when `VALKYRIE_TEST_VOLUMES` names the mounted images.
- `repo_test.go` fails if any file in the repository contains your home folder
  path. Keep local paths out of code, docs and fixtures.

## Adding an API endpoint

The API is described in `api/openapi.yaml`, and three things must stay in step
with it. Follow [docs/API.md](docs/API.md#adding-an-endpoint):

1. Describe it in `api/openapi.yaml`.
2. Add the route to `Routes()` in `internal/server/server.go` and write the handler.
3. Add a Bruno request in `api/bruno/` with a docs block.
4. Run `make api` and use the generated types in the UI.

`internal/server/contract_test.go` fails if the routes, the OpenAPI file and the
Bruno collection disagree, or if a route can be reached without a token.

## Guide voice clips

The guide's lines are in `tools/voice/lines.json`. Each voice character's
recordings are in `web/public/voice/<voice>/<line>.m4a`, and the binary
includes them. To change a line or add a voice, record again with Orpheus:

```sh
# Apple Silicon (Python 3.10-3.13 and ffmpeg). The model is about 3.5 GB.
python3 -m venv .venv-voice && .venv-voice/bin/pip install mlx-audio
.venv-voice/bin/python tools/voice/make_voice.py all --voices tara,leo --force
```

On an NVIDIA GPU, use `--engine vllm` after `pip install orpheus-speech`.
`record` saves raw takes in `tools/voice/raw/` (git-ignored). `finish` trims
the long silences Orpheus leaves, evens out the volume, and writes the `.m4a`
files. Listen to every clip before committing it.

## Style

- Go: `gofmt`, `go vet`, standard library first. No CGO in release builds.
  Errors say what happened and what to do, in plain words.
- TypeScript: strict mode, no `any`. Every screen handles loading, empty, error
  and disconnected states, each with a test.
- UI text is short and plain. Every control has an accessible name; e2e runs
  axe on every screen.
- Comments explain why, not what.
- Keep commits focused, and describe in the message what you tested.

## Reporting security problems

Please don't open a public issue. See [SECURITY.md](SECURITY.md).
