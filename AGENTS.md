# Project Instructions for AI Agents

This file provides instructions and context for AI coding agents working on this project.

## Agent skills

### Issue tracker

Issues live in GitHub Issues for `jonbaldie/gleam` (via `gh`). See `docs/agents/issue-tracker.md`.

### Triage labels

Default five-role vocabulary: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context layout — root `CONTEXT.md` plus `docs/adr/`. See `docs/agents/domain.md`.

## Git Worktrees

- Always work on git worktrees located in the `.worktrees/` directory.

## Build & Test

Follow [Develop in Docker](README.md#develop-in-docker) for a standalone environment.
Inside the development image, run `./scripts/test-dev.sh` for the build, lint,
Redis integration tests, and external module check. Use `go build ./...` to
compile and `go test ./...` for a quick test run. The Redis tests skip unless
`GLEAM_TEST_REDIS_URL` is set. The script sets it for you.

For mutation tests, set `GOMAXPROCS=1` and pass `--workers=1` to `mutago` to keep the host responsive. This applies to local runs only; see `.github/workflows/mutation.yml` for the pinned Mutago version and its coverage, MSI, logger, timeout, and package arguments.

## Architecture Overview

_Add a brief overview of your project architecture_

## Conventions & Patterns

_Add your project-specific conventions here_
