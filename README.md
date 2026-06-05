# crashctl

Crash analysis CLI — Firebase Crashlytics top issues, stack traces, git blame.

## Install

```sh
make install        # builds and copies to ~/.local/bin/crashctl
```

## Prerequisites

- `firebase` CLI authenticated (`firebase login` or `FIREBASE_TOKEN`)
- `git` in PATH
- `FIREBASE_TOKEN` or `GOOGLE_APPLICATION_CREDENTIALS` set

## Commands

| Command      | Description                                      |
|--------------|--------------------------------------------------|
| `top`        | Top N crash issues for a Firebase app            |
| `issue`      | Full detail + stack trace for a single issue     |
| `trend`      | Crash trend (by day) for an app or issue         |
| `blame`      | Annotate stack frames with `git blame`           |
| `diag`       | Check all required tools and credentials         |
| `cheatsheet` | Print a compact quick-reference card             |

Every command accepts `--json` for structured output:

```json
{"schema_version":"1","verdict":"pass","result":{...}}
{"schema_version":"1","verdict":"fail","error":{"code":"...","message":"...","suggestion":"..."}}
```

Exit codes: `0` success · `1` failure · `2` usage error · `3` not found

## Quick start

```sh
# Check your environment
crashctl diag

# Top 10 crashes
crashctl top --app 1:123456789:android:abcdef

# Stack trace for one issue
crashctl issue --issue abc123def456

# 30-day trend
crashctl trend --app 1:123456789:android:abcdef --days 30

# Git blame the top crash
crashctl blame --issue abc123def456 --path /path/to/your/repo

# Pipeline usage
ISSUE=$(crashctl top --app $APP --json | jq -r '.result.issues[0].issue_id')
crashctl blame --issue $ISSUE --path . --json
```

## Development

```sh
make build    # compile to ./bin/crashctl
make test     # run tests
make tidy     # go mod tidy in all modules
make clean    # remove ./bin/
```

Module layout:

```
crashctl/
├── go.work
├── Makefile
├── cmd/crashctl/      # Cobra CLI entrypoint
│   ├── go.mod
│   └── main.go
└── pkg/crashctl/      # business logic, pure functions
    ├── go.mod
    └── core.go
```
