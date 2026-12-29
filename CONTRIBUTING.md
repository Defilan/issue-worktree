# Contributing to issue-worktree

Contributions are welcome.

## Development

Requirements are Go 1.27 or newer, git, and a Unix system (macOS or Linux).

Run the checks before sending a change:

```sh
gofmt -l .
go vet ./...
go test ./... -count=1 -timeout 300s
```

## Pull requests

Keep changes focused and include tests for behavior changes. Sign off every commit with `git commit -s` to certify the Developer Certificate of Origin:

https://developercertificate.org/

Use conventional commit subjects such as `feat:`, `fix:`, and `test:`.
