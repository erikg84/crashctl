# crashctl — agent guidance

Go CLI for Firebase Crashlytics analysis (top issues, stack traces, git blame).
Default branch: `main`. Module path: `github.com/dallaslabs/crashctl/{cmd,pkg}`.

## Workspace layout

Multi-module Go workspace (`go.work`, Go 1.23.0 — older than the sibling `*ctl`
repos which are on 1.26):

- `cmd/crashctl/` — thin cobra entry point (`main.go`). It **imports and calls
  into `pkg/crashctl`** (`crashctl "github.com/dallaslabs/crashctl/pkg"`);
  command wiring only, no business logic here.
- `pkg/crashctl/core.go` — all business logic (Firebase CLI invocation, parsing,
  git blame annotation).
- `go.work.sum` is checked in; `make tidy` updates both module go.mods.

## Commands

Use the Makefile, never raw `go` at repo root:

```
make build    # compiles bin/crashctl from cmd/crashctl
make install  # build + copy to ~/.local/bin/crashctl
make test     # go test ./... in pkg then cmd
make tidy     # go mod tidy in both modules
make clean    # rm -rf bin/
```

## Gotchas

- Subcommands call `os.Exit` inside `RunE` (usage errors exit 2; envelope
  failures go through `exitCode(env)`), so errors never bubble to cobra.
- Universal JSON envelope: `{"schema_version":"1","verdict":"pass|fail",...}`;
  every command has a `--json` flag.
- Shells out to the `firebase` CLI — needs `firebase login` or
  `FIREBASE_TOKEN`/`GOOGLE_APPLICATION_CREDENTIALS`; `crashctl diag` verifies.
- `trend --days` defaults to 7. `issue` and `blame` require `--issue`;
  `top` requires `--app` (Firebase App ID, e.g. `1:123:android:abc`).
- No test files exist yet (`make test` passes trivially).