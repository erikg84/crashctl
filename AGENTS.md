# crashctl — agent guidance

Go CLI for Firebase Crashlytics analysis (top issues, stack traces, trends, git blame).
Default branch: `main`. Module path: `github.com/dallaslabs/crashctl/{cmd,pkg}`.

## Workspace layout

Multi-module Go workspace (`go.work`, Go 1.23.0 — older than the sibling `*ctl`
repos which are on 1.26):

- `cmd/crashctl/` — thin cobra entry point (`main.go`). It **imports and calls
  into `pkg/crashctl`** (`crashctl "github.com/dallaslabs/crashctl/pkg"`);
  command wiring only, no business logic here. `main_test.go` builds the
  binary and runs it end to end against fake servers.
- `pkg/crashctl/` — all business logic, **stdlib only** (no oauth2 dependency):
  - `api.go` read-only Crashlytics REST client (`firebasecrashlytics.googleapis.com/v1alpha`,
    the surface firebase-tools uses) and Google error -> stable code mapping
  - `auth.go` credential discovery (`GOOGLE_APPLICATION_CREDENTIALS`, `PLAY_KEY_FILE`,
    gcloud ADC) and service-account JWT / refresh-token flows
  - `registry.go` `--app` alias resolution from `$FIREBASE_APPS_FILE`
    (default `~/.config/dallaslabs/firebase-apps.json`, shared with perfctl)
  - `errors.go` stable codes (`MISSING_CREDENTIALS`, `HUMAN_ACTION_REQUIRED`, ...)
  - `core.go` envelope, `Service` (top/issue/trend/blame), diag
- `go.work.sum` is checked in; `make tidy` updates both module go.mods.

## Commands

Use the Makefile, never raw `go` at repo root:

```
make build    # compiles bin/crashctl from cmd/crashctl
make install  # build + copy to ~/.local/bin/crashctl
make test     # go test ./... in pkg then cmd (hermetic: httptest fakes)
make tidy     # go mod tidy in both modules
make clean    # rm -rf bin/
```

`bin/crashctl` is tracked in git; rebuild it (`make build`) when committing code changes.

## Gotchas

- Subcommands exit inside `RunE` via `finish()` (`ExitCodeFor`: usage 2,
  not-found/UNKNOWN_APP 3, else 1), so errors never bubble to cobra.
- Universal JSON envelope: `{"schema_version":"1","verdict":"pass|fail",...}`;
  every command has a `--json` flag. `MarshalPretty` does not HTML-escape.
- **Never shell out to `firebase` for Crashlytics data**: `crashlytics:issues:*`
  does not exist in firebase-tools 13+. diag reports the CLI with code
  `UNSUPPORTED_FIREBASE_CLI` for information only.
- The client must stay read-only (GET only; tests fail on any other method).
- API quirks seen live: `topIssues` rejects `filter.issue.id` (HTTP 400). Use
  `topVariants` for issue-scoped counts. `issues/{id}` rejects filter params.
  `events` defaults to the last 7 days, so pass the window and fall back to
  `events:batchGet` on the issue's `sampleEvent`. int64 fields arrive as
  strings, and users arrive as `impactedUsersCount`.
- End-user ADC needs `x-goog-user-project`. The client sends the target project
  (or the project number from the App ID) only for authorized_user credentials.
- Never print or log credential contents or tokens. `Credentials` JSON carries
  only source, path, kind, project and the SA email.
- `--days` is 1-90 (API window). `issue`, `trend` and `blame` now require `--app`
  (the API path needs the App ID).
