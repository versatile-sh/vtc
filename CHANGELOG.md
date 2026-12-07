# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org).

## [Unreleased]

### Added

- `gate.yml` (version 1): gates of steps with `run` (one command or a list), `needs`, `locks`, `env`, `dir` and `timeout`; unknown keys, duplicate ids, unknown needs and cycles are rejected at load with the file, the step and the fix.
- `gate init`: writes `gate.yml` from a mise task (`--from mise:<task>`, each top-level `run` entry becomes a step, task entries are expanded to their leaf commands, `depends` become `needs`), or a commented starter file; adds `.gate/` to `.gitignore`.
- `gate plan`: the steps in waves, with needs and locks.
- `gate run`: parallel by default (`--jobs`), `--serial` for the reference run, `--fail-fast`, `--only`, `--label`; keeps going after a failure, skips the dependents of a failed step, never runs two holders of a lock together; a `TMPDIR` per step; timeouts and Ctrl-C kill the whole process group.
- A run record per run under `.gate/runs/`: `report.json` (schema 1, with wall time, CPU time and peak memory from `wait4`) and one log per step; a run folder is never overwritten.
- `gate report`: steps by wall time, failures with the end of their logs, total wall against the sum of step walls.
- `gate compare`: `SAME` or `DIFF` per step and an exit code, the parity proof between a serial and a parallel run.
- `--json` on `plan`, `run`, `report` and `compare`.
