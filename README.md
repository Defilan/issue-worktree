# issue-worktree

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

`issue-worktree` creates a locked git worktree for an issue in any configured GitHub repository, then optionally launches an interactive agent or a background auto command. It generalizes a repo-specific shell script into one binary with repo and agent profiles.

Requirements: Go 1.27 or newer, git, and macOS or Linux. `gh` is required only when the branch name is derived from GitHub issue metadata.

## Install

```sh
go install github.com/defilan/issue-worktree/cmd/issue-worktree@latest
```

## Quick start

Create `~/.config/issue-worktree/config.yaml` or copy [examples/config.yaml](examples/config.yaml). The file is read from `$XDG_CONFIG_HOME/issue-worktree/config.yaml` when that directory is absolute, otherwise from `~/.config/issue-worktree/config.yaml`.

```yaml
agents:
  opencode:
    tui: ["opencode"]
    auto: ["opencode", "run", "--auto", "--format", "json", "{prompt}"]
    resume: ["opencode", "--session", "{session}", "{worktree}"]
    prompt: "Plan the fix for {repository}#{issue}."
    prompt_clipboard: true
    env_unset: ["OPENCODE_CONFIG"]
    session_pattern: '"sessionID":"(ses_[^"]+)"'

repos:
  example:
    path: ~/code/example
    remote: origin
    base: main
    agent: opencode
```

Then run:

```sh
issue-worktree open 42 --repo example --tui
```

For a background run:

```sh
issue-worktree open 42 --repo example --auto
issue-worktree status 42 --repo example
issue-worktree watch 42 --repo example
issue-worktree stop 42 --repo example
issue-worktree resume 42 --repo example
issue-worktree done 42 --repo example
```

## Commands

| Command | Behavior |
|---|---|
| `open <issue>` | Create or reuse the worktree for the issue. Flags: `--repo`, `--branch`, `--agent`, `--tui`, `--auto`, `--no-launch`, `--dry-run`, `--config`. |
| `status <issue>` | Show the recorded background run, liveness, and the last 20 log lines. Missing state is reported without an error. |
| `watch <issue>` | Print the last 40 log lines, then follow appended bytes until interrupted. |
| `stop <issue>` | Send `SIGTERM` to the background process group, wait up to two seconds, and report whether it stopped. The worktree is left in place. |
| `resume <issue>` | Refuse while the run is alive. Execute the configured resume command in the worktree. |
| `done <issue>` | Refuse a missing, unregistered, dirty, active, foreign-locked, or in-use worktree. Unlock only this tool's lock and remove without force. The branch is kept. |
| `version` | Print the version. |

`--config` is a persistent flag available on every command that reads configuration.

### Mode selection

`open` uses the repo `default_mode` when none of `--tui`, `--auto`, or `--no-launch` is given. The global default is `none`. The three flags are mutually exclusive. Agent flags such as opencode's own `--auto` belong in the agent template, not in the global mode flag.

On reuse, the existing worktree branch is reported and used. An explicit `--branch` does not rename an existing worktree.

`--dry-run` performs no mkdir, fetch, lock, state write, log write, or launch. It still reads config and, when `--branch` is omitted, GitHub issue metadata.

## Configuration

Top-level fields:

| Field | Default | Behavior |
|---|---|---|
| `state_dir` | `$XDG_STATE_HOME/issue-worktree` if absolute, else `~/.local/state/issue-worktree` | State and log root. Absolute, `~/...`, or relative to the config file. |
| `agents` | empty map | Named launch profiles. |
| `repos` | required | Named repository profiles. |

Repo fields:

| Field | Default | Behavior |
|---|---|---|
| `path` | required | Local clone path. Absolute, `~/...`, or relative to the config file. |
| `remote` | `origin` | Remote fetched and used as the base ref source. |
| `base` | `main` | Base branch under `remote`. |
| `worktree_root` | parent of `path` | Directory holding created worktrees. |
| `worktree_prefix` | `<basename of path>-wt-` | Worktree directory prefix, without path separators. |
| `shared_bin` | empty | Optional shared tools directory linked as `<worktree>/bin` when creating a worktree. |
| `exclude` | `[]` | Entries appended to the repository's `.git/info/exclude` when creating a worktree. |
| `feature_labels` | `["kind/feature", "enhancement"]` | Exact labels that select the `feat/` prefix. Use `[]` to always select `fix/`. |
| `repository` | parsed from the remote URL | GitHub `owner/repo`. Required when the remote is not GitHub and the branch must be derived. |
| `agent` | empty | Agent profile used by default. |
| `default_mode` | `none` | `none`, `tui`, or `auto`. |

Agent fields:

| Field | Behavior |
|---|---|
| `tui` | Argv template for interactive launch. |
| `auto` | Argv template for background launch. |
| `resume` | Argv template for resume. |
| `prompt` | Prompt text template. Copied only when `prompt_clipboard` is true. |
| `prompt_clipboard` | Attempt a platform clipboard copy for TUI prompts. Failure is nonfatal. |
| `env_unset` | Environment variable names removed from launched commands. |
| `session_pattern` | Regular expression with a capturing group. The first group is used as `{session}` on resume. |

Templates are argv lists, not shell strings. `{issue}`, `{profile}`, `{branch}`, `{worktree}`, `{repository}`, `{prompt}`, and `{session}` are substituted as literal argument text. `${VAR}` is left for a shell if the template explicitly invokes one. An unknown or unavailable placeholder is an error. `{session}` is available only in the `resume` command template, and only when the run log matches `session_pattern`. `prompt` is expanded only when the auto or resume template references `{prompt}`, or when a TUI prompt is displayed or copied.

## Worktree behavior

- Branch name derivation uses `gh issue view <issue> --repo <repository> --json title,labels,state`, read-only. Closed issues produce a warning and continue.
- A new branch is created from `<remote>/<base>` without upstream tracking. An existing local branch is checked out as-is.
- A registered worktree whose directory was deleted is unlocked only when the lock reason belongs to this tool, its registration is removed, and it is recreated. Stale cleanup removes only that registration.
- An existing directory that is not a registered worktree is refused and left untouched.
- Created and reused worktrees are locked with a reason naming `issue-worktree done`. A lock with a different reason is refused by reuse, stale repair, and `done`.
- Shared bin linking and exclude entries apply only when a worktree is created. Existing paths are never replaced.

## Background runs

`--auto` starts the configured auto argv under a hidden supervisor in a new session and process group. State is written atomically to `<state_dir>/runs/<profile>/<issue>.json`; output goes to `<state_dir>/logs/<profile>/<issue>.log`. Lifecycle locks use `<state_dir>/locks/<profile>/<issue>.lock`. These directories use mode `0700` and files use mode `0600`.

Open, auto startup, stop, resume, and `done` serialize on the lifecycle lock for a profile and issue. Stop and resume hold the lock through state changes and resume validation; exec releases the lock as the command starts. An auto launch checks for an active run before worktree mutation and again under the lock. A new auto launch refuses while a recorded run is alive. A new launch truncates the previous log and replaces state with a new generation; `watch` resets to the new log when that happens. `done` removes the state file on success and keeps the log.

The supervisor records `running`, then `exited` with exit code 0, or `failed` with the exit code or error. `stop` sends `SIGTERM` to the process group. It does not send `SIGKILL`, and it does not remove the worktree.

No notifications, config pulls, or caffeinate wrappers are built in. Put those in the configured command or a wrapper script.

## LLMKube migration

The generic auto supervisor does not parse `lk-auto` state or session files. The LLMKube profile can invoke the existing scripts, but `status`, `watch`, and `resume` from this tool use the generic state and log. A wrapper is needed before the old `lk-issue` can be retired.

```yaml
agents:
  llmkube-bot:
    tui: ["opencode-agent"]
    auto: ["caffeinate", "-i", "lk-auto", "{issue}", "{worktree}"]
    prompt: "Plan the fix for {repository}#{issue}."
    prompt_clipboard: true
    env_unset: ["OPENCODE_CONFIG"]

repos:
  llmkube:
    path: ~/stuffy/code/ai/llmkube
    remote: upstream
    base: main
    shared_bin: ~/stuffy/code/ai/.llmkube-bin
    exclude: ["/bin"]
    feature_labels: ["kind/feature", "enhancement"]
    agent: llmkube-bot
    default_mode: auto
```

## Limitations

- macOS and Linux only. Windows is not supported.
- No prebuilt release archives in v1. Install with `go install` or build from source.
- `done` has no force flag, saves no patch, and never deletes the branch. Ignored files do not block `done` and are removed with the worktree.
- `resume` verifies that the recorded worktree is registered for the selected repository before executing.
- Process inspection includes the invoking process, so run `done` from outside the target worktree. On Linux it inspects processes owned by the current user, fails closed on unreadable entries for those processes, and refuses when `/proc` is mounted with `hidepid`.
- Reusing a detached registered worktree is allowed; its reported branch is empty.
- Process-group stop does not kill daemonized grandchildren that create their own session.
- Process liveness uses recorded pid and pgid values. Pid reuse is possible in principle.
- No live GitHub or opencode integration tests run in CI. Tests use local git repositories and stub commands.

## Development

```sh
gofmt -l .
go vet ./...
go test ./... -count=1 -timeout 300s
```

See [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
