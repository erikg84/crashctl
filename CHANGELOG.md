# Changelog

Reconstructed from git history on 2026-12-13.

## Unreleased

- Windows: resolve the default registry and gcloud ADC paths via
  `%USERPROFILE%` / `%APPDATA%\gcloud` (Windows has no `HOME`), so the default
  `%USERPROFILE%\.config\dallaslabs\firebase-apps.json` is found without
  `FIREBASE_APPS_FILE`.

- Replace the `firebase crashlytics:issues:list/get/trend` subprocess calls
  (removed from firebase-tools; every command failed) with the read-only
  Crashlytics REST API (`firebasecrashlytics.googleapis.com/v1alpha`, as used
  by firebase-tools' own Crashlytics tools). Stdlib-only auth via
  `GOOGLE_APPLICATION_CREDENTIALS`, `PLAY_KEY_FILE` or gcloud ADC.
- Per-app selection: `--app` accepts a Firebase App ID, a registry alias or a
  package; `--project` and `--platform` flags; registry at
  `$FIREBASE_APPS_FILE` (shared with perfctl; `firebase_project` matches appctl).
  New `apps` command.
- Stable error codes in the v1 envelope: `MISSING_CREDENTIALS`, `AUTH_FAILED`,
  `HUMAN_ACTION_REQUIRED` (with the exact `gcloud` grant/enable command),
  `UNKNOWN_APP`, `CRASHLYTICS_API_ERROR`; diag marks the firebase CLI
  `UNSUPPORTED_FIREBASE_CLI`.
- `top`/`trend` gain `--days` (1-90) and `--type`; results carry `error_type`,
  `console_url`, app-wide totals and `source`. `trend` no longer fabricates a
  zero-filled series on failure. `issue`/`trend`/`blame` require `--app`.
- `blame` locates bare Crashlytics file names with `git ls-files`.
- First test suite: hermetic pkg tests and end-to-end binary tests.

## 2026-06

- Initial commit (`69991cb`): crashctl CLI skeleton —
  - Cobra CLI with JSON envelope output; thin `cmd/` layer calling the
    `pkg/crashctl` library.
  - Crashlytics commands via the `firebase` CLI: `top`, `issue`, `trend`.
  - `blame` — annotate crash stack frames with `git blame`.
  - `diag` environment/credential checks and `cheatsheet` quick reference.
  - Multi-module Go workspace (`cmd/crashctl`, `pkg/crashctl`, Go 1.23),
    Makefile with build/install/test/tidy/clean targets.