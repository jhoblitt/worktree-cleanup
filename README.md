# worktree-cleanup

[![ci](https://github.com/jhoblitt/worktree-cleanup/actions/workflows/ci.yml/badge.svg)](https://github.com/jhoblitt/worktree-cleanup/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/jhoblitt/worktree-cleanup/badge)](https://scorecard.dev/viewer/?uri=github.com/jhoblitt/worktree-cleanup)

Remove git worktrees whose GitHub pull request or GitLab merge request is merged or closed. A worktree is removed only when the forge proves its HEAD commit is preserved, and never while it holds uncommitted, untracked, or non-disposable ignored files.

## Install

```sh
go install github.com/jhoblitt/worktree-cleanup/cmd/worktree-cleanup@latest
```

## Usage

None yet.

## Development

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/);
commitlint enforces this on every pull request. Every GitHub Action is pinned
to a commit SHA: run `pinact run` after editing a workflow and `actionlint`
before committing it. Where a `Makefile` is present, `make check` is the local gate,
`make tools` installs the pinned linter, and that pin lives in the `Makefile`.

## License

[Apache-2.0](LICENSE)
