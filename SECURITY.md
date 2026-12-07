# Security policy

Report a vulnerability privately through [versatile.sh/contact](https://versatile.sh/contact). Do not open a public issue for it.

Include the affected version or commit, the steps to reproduce, and the impact you observed. You get an acknowledgement, and a fix or a decision is shared with you before any public disclosure.

gate runs the commands written in `gate.yml` through `sh -c`, with the environment of the shell that started it. Treat `gate.yml` like a script: run only files you trust. `gate init --from mise:<task>` runs `mise tasks info` and writes what it reads; review the generated file before the first run. gate never sends data over the network; its outputs are local files under `.gate/runs`. The values of a step's `env` in `gate.yml` are not copied into the run record; commands are recorded as written, including the `export` prefixes `gate init --from mise` generates for nested tasks, so keep secrets out of commands and task definitions.
