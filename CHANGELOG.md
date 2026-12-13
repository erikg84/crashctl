# Changelog

Reconstructed from git history on 2026-12-13.

## Unreleased

## 2026-06

- Initial commit (`69991cb`): crashctl CLI skeleton —
  - Cobra CLI with JSON envelope output; thin `cmd/` layer calling the
    `pkg/crashctl` library.
  - Crashlytics commands via the `firebase` CLI: `top`, `issue`, `trend`.
  - `blame` — annotate crash stack frames with `git blame`.
  - `diag` environment/credential checks and `cheatsheet` quick reference.
  - Multi-module Go workspace (`cmd/crashctl`, `pkg/crashctl`, Go 1.23),
    Makefile with build/install/test/tidy/clean targets.