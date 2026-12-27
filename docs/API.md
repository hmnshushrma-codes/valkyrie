# Valkyrie local API

`valkyrie serve` runs an HTTP API and the web UI on `127.0.0.1`. Only this
computer can connect. The API is described in [`api/openapi.yaml`](../api/openapi.yaml),
which is the source of truth: the server's routes, the TypeScript types in
`web/src/api/schema.d.ts` and the [Bruno](https://www.usebruno.com/) collection in
`api/bruno/` are all checked against it.

## Quick start

```sh
# 1. Build and start the server on a fixed port, writing the session token to a file.
go build -o valkyrie ./cmd/valkyrie
./valkyrie serve --port 8787 --no-open --token-file dev.valkyrie-token

# 2. Call it.
TOKEN=$(cat dev.valkyrie-token)
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8787/api/v1/health
```

The token changes every time the server starts. `dev.valkyrie-token` is
readable only by you (mode 0600 on macOS and Linux, a protected ACL for your
user only on Windows), is git-ignored (`*.valkyrie-token`) and is deleted
when the server stops. The file name must end in `.valkyrie-token`.

### Getting the session token

There are two ways:

- **Token file** (for tools and scripts): `--token-file NAME.valkyrie-token`, as above.
- **Link code** (what the browser does): `serve` opens
  `http://127.0.0.1:PORT/#code=…`. The page sends the code to
  `POST /api/v1/session` and gets the token back. A code works once and
  expires after 2 minutes. Press Enter in the `serve` terminal to print a
  fresh link (it is not opened automatically). The code is in the URL
  fragment, so it never reaches server logs or the `Referer` header.

The browser keeps the token in `sessionStorage`: reloading the tab keeps
the session, and closing the tab ends it.

### Using the Bruno collection

1. Open `api/bruno` in Bruno.
2. Copy `environments/example.bru` to `environments/local.bru`. Every file
   in `environments/` except the example is git-ignored.
3. Put your token in `token` and your port in `baseUrl` and `host`.
4. Select the `local` environment.

The usual flow is: *Start scan* → *Get job* (until it succeeds; it gives `plan_id`)
→ *List rows* → *Include or skip rows* → *Get plan* (for the counts) →
*Apply plan* with those counts → *List runs* → *Undo run*.

## Rules every request follows

- **Host**: must be `127.0.0.1:PORT` or `localhost:PORT`. Anything else
  gets `403 forbidden_host`. This stops DNS rebinding.
- **Origin**: if present, it must be this server. Cross-site requests
  (`Sec-Fetch-Site: cross-site`) are refused. No CORS headers are ever sent.
- **Token**: `Authorization: Bearer <token>` on every request except
  `POST /session`. The token is not accepted in a query string or cookie.
- **Bodies**: JSON only, size-limited, and unknown fields are refused.
  The client never sends paths to copy: it sends row ids, and the server
  applies the manifest it generated.
- **Errors** always look like this:

  ```json
  { "code": "stale_confirmation", "message": "…", "details": { "files": 3, "bytes": 1024 } }
  ```

  The codes are listed in `components.schemas.Error` in the OpenAPI file.
- **Jobs**: scan, apply and undo return a job (`202`). Follow it with
  `GET /jobs/{id}` or the Server-Sent Events stream `GET /jobs/{id}/events`.
  Each event is the whole job, so after a reconnect the latest event is all
  you need. Send `Last-Event-ID` to skip events you have already seen.
  Only one job runs at a time. The OS file lock on the runs folder also
  stops the CLI and the server from applying or undoing at the same time.
- **Confirmation**: apply must repeat the plan's file count and byte total,
  and undo must repeat the run's file count. If the plan changed since the
  user saw those numbers, you get `409 stale_confirmation` with the new
  numbers in `details`.

## Web UI development

```sh
./valkyrie serve --port 8787 --no-open      # terminal 1
cd web && npm install && npm run dev        # terminal 2 (Vite on 5173)
```

Open the link that `serve` printed, but change the port to `5173`. Vite
proxies `/api` to `127.0.0.1:8787` and rewrites `Host` and `Origin`, so the
server's checks stay the same in development. Do not relax them instead.

`npm run build` writes the UI into `internal/webui/dist`, which `go:embed`
puts into the binary. `make build` does both.

## Adding an endpoint

1. **Describe it in `api/openapi.yaml`** first: path, `operationId`, request
   and response schemas, and `default: { $ref: "#/components/responses/Error" }`.
   Add any new error code to the `Error.code` enum.
2. **Add the route** to `Routes()` in `internal/server/server.go` and write
   the handler. Use `decode` for bodies and `errf`/`fail` for errors. Take
   row or run ids from the client, never file paths to act on.
3. **Add a Bruno request** at `api/bruno/<area>/<name>.bru`. Use
   `{{baseUrl}}` and `{{…Id}}` variables, a realistic example body and a
   short `docs` block.
4. **Regenerate the TypeScript types**: `cd web && npm run gen:api`.
5. **Test it**: add success and failure cases to
   `internal/server/server_test.go`, then run `go test ./...`.
   `TestContractRoutesOpenAPIBruno` fails if the route table, the OpenAPI
   file and the Bruno collection disagree. `TestContractErrorCodes` fails if
   the server uses an error code the spec does not list.
