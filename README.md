# crashctl

Crash analysis CLI: Firebase Crashlytics top issues, stack traces, trends and git blame.

Data comes from the **Crashlytics REST API**
(`firebasecrashlytics.googleapis.com/v1alpha`). This is the surface firebase-tools
itself uses for its Crashlytics tools (`lib/crashlytics/*.js` in firebase-tools
15.x). The `firebase crashlytics:issues:*` commands that crashctl used to shell out
to do not exist in current firebase-tools, so crashctl no longer runs the
`firebase` CLI. Every call is a read-only `GET`. crashctl never writes to Firebase.

> The API is `v1alpha`: it is what Google's own tooling calls, but it is not a
> GA-stable contract. If it changes, failures surface as `CRASHLYTICS_API_ERROR`
> (unexpected status or unparseable body). The BigQuery Crashlytics export is
> the documented fallback (see "Why REST, not BigQuery" below).

## Install

```sh
make install        # builds and copies to ~/.local/bin/crashctl
```

## Prerequisites

- `git` in PATH (for `blame`)
- Google credentials, first match wins:
  1. `GOOGLE_APPLICATION_CREDENTIALS`: service-account (or authorized_user) JSON
  2. `PLAY_KEY_FILE`: the same variable appctl uses for its service account
  3. gcloud application-default credentials
     (`gcloud auth application-default login`; `$CLOUDSDK_CONFIG` honoured;
     `~/.config/gcloud`, or `%APPDATA%\gcloud` on Windows)
- The principal needs **Firebase Crashlytics Viewer**
  (`roles/firebasecrashlytics.viewer`) on the app's project, and the project
  needs **`firebasecrashlytics.googleapis.com` enabled**. When either is missing,
  crashctl fails with `HUMAN_ACTION_REQUIRED` and prints the exact `gcloud`
  command to run.

`crashctl diag` checks all of this locally (no network).

## Selecting an app (`--app`, `--project`, `--platform`)

`--app` accepts any of:

- a Firebase App ID: `1:<project_number>:android:<id>` (from `mobilesdk_app_id`
  in `google-services.json`, or `GOOGLE_APP_ID` in `GoogleService-Info.plist`)
- an alias from the app registry
- an Android package or iOS bundle id that appears in the registry

The registry is `$FIREBASE_APPS_FILE` (default
`~/.config/dallaslabs/firebase-apps.json`; on Windows
`%USERPROFILE%\.config\dallaslabs\firebase-apps.json`, because Windows does not
set `HOME`). perfctl reads the same file:

```json
{"apps": {
  "overheadview": {
    "firebase_project": "overhead-499219",
    "android_package": "org.dallaslabs.overhead",
    "firebase_app_id_android": "1:<num>:android:<id>",
    "ios_bundle_id": "org.dallaslabs.overhead",
    "firebase_app_id_ios": "1:<num>:ios:<id>"
  }
}}
```

`firebase_project` matches the per-app `firebase_project` field in appctl's
registry/profile. The project is resolved in this order: `--project`, then the
registry's `firebase_project`, then `FIREBASE_PROJECT_ID` / `FIREBASE_PROJECT`.
The API path itself only needs the App ID, which embeds the project number.
The project is only sent as the quota project (`x-goog-user-project`) when
crashctl runs with end-user ADC. `--platform android|ios` picks which of an
alias's apps to use. The default is android, falling back to ios.

## Commands

| Command      | Description                                                        |
|--------------|--------------------------------------------------------------------|
| `top`        | Top N issues by event count (`--days` 1-90, `--type`, `--limit`)   |
| `issue`      | Issue metadata, counts over `--days`, stack of the latest event    |
| `trend`      | Events and impacted users per UTC day (app or `--issue`)           |
| `blame`      | Annotate stack frames with `git blame` (bare file names located via `git ls-files`) |
| `apps`       | Print the app registry                                             |
| `diag`       | Check tools, credentials and registry (no network)                 |
| `cheatsheet` | Print a compact quick-reference card                               |

`--type` takes `all` (the default), `fatal`, `non_fatal` or `anr`, comma separated.

Every command accepts `--json`:

```json
{"schema_version":"1","verdict":"pass","result":{...}}
{"schema_version":"1","verdict":"fail","error":{"code":"...","message":"...","suggestion":"..."}}
```

### Error codes

| Code | Exit | Meaning / next step |
|------|------|---------------------|
| `usage-error` | 2 | bad or missing flag (`--app`, `--issue`, `--days` outside 1-90, `--type`) |
| `not-found` | 3 | app, issue or event not found by the API |
| `UNKNOWN_APP` | 3 | `--app` is neither an App ID nor a registry alias; the suggestion shows the registry entry to add |
| `MISSING_CREDENTIALS` | 1 | no usable credentials (see Prerequisites) |
| `AUTH_FAILED` | 1 | credentials found but rejected (revoked key, expired refresh token) |
| `HUMAN_ACTION_REQUIRED` | 1 | a person must grant `roles/firebasecrashlytics.viewer`, enable `firebasecrashlytics.googleapis.com`, or add an App ID to the registry. The suggestion carries the exact command |
| `CRASHLYTICS_API_ERROR` | 1 | any other API failure (400, 429, 5xx, unexpected body) |
| `UNSUPPORTED_FIREBASE_CLI` | n/a | diag only: marks the `firebase` CLI check (firebase-tools has no `crashlytics:issues:*`); crashctl does not use it |

Exit codes: `0` success, `1` failure, `2` usage error, `3` not found.

### Result notes

- `top`: `total_users`, `total_sessions` and `crash_free_users_percent` are
  app-wide totals for the window. They are only populated for Crashlytics SDKs
  that report crash-free metrics.
- `trend`: makes one API query per UTC day. App-level `users` is the sum of
  per-issue impacted users, so a user hit by two issues counts twice. `crashes`
  counts events of the selected `--type` (all types by default).
- `issue`: counts come from the `topVariants` report, because the API rejects
  `filter.issue.id` on `topIssues`. If no event falls inside the window, the
  stack comes from the issue's `sampleEvent`.

## Quick start

```sh
crashctl diag
crashctl top --app overheadview --days 30
crashctl top --app 1:123456789:android:abcdef --type fatal --json
crashctl issue --app overheadview --issue <ISSUE_ID> --days 30
crashctl trend --app overheadview --days 14
crashctl blame --app overheadview --issue <ISSUE_ID> --path /path/to/repo

# Pipeline usage
ISSUE=$(crashctl top --app $APP --json | jq -r '.result.issues[0].issue_id')
crashctl blame --app $APP --issue $ISSUE --path . --json
```

## Why REST, not BigQuery

The Crashlytics BigQuery export would also work. But it needs the export
enabled per project (Firebase console > Project settings > Integrations >
BigQuery), it only holds data from the day it was enabled, and it costs query
spend. The v1alpha REST API works today for every project that has Crashlytics
data, needs only the viewer role, and matches what firebase-tools ships. If
the alpha API is withdrawn, add a `bq query` source (read-only) against
`<project>.firebase_crashlytics.<app>_ANDROID`.

## Development

```sh
make build    # compile to ./bin/crashctl
make test     # hermetic tests (fake token server + fake Crashlytics API)
make tidy     # go mod tidy in all modules
make clean    # remove ./bin/
```

`CRASHCTL_API_BASE` overrides the API origin and version (tests, proxies).

Module layout:

```
crashctl/
├── go.work
├── Makefile
├── cmd/crashctl/      # Cobra CLI entrypoint (+ end-to-end tests of the binary)
└── pkg/crashctl/      # business logic, stdlib only
    ├── api.go         # read-only Crashlytics REST client + error mapping
    ├── auth.go        # service-account JWT / authorized_user token sources
    ├── registry.go    # alias -> Firebase app resolution
    ├── errors.go      # stable error codes, exit-code mapping
    └── core.go        # top / issue / trend / blame / diag
```
