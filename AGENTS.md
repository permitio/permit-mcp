# Agent instructions

`main` is version 2.0 of Permit MCP, a Go rewrite that starts from scratch and is a work in
progress. Version 1.x is on `release/v1`; do not copy code from it or depend on it.

[CONTRIBUTING.md](CONTRIBUTING.md) has the setup and the command of every check. Before you commit:

```sh
bin/prek run --all-files
.github/scripts/test.sh
```

## Rules

- **No tool takes a user to act as.** The acting user comes from how the server authenticated its
  caller. An input may name a user only as the subject of a question, and then it is listed in
  `internal/tools/identity_test.go`.
- **This repository is public.** Code, comments, tests, docs, branch names, commits and pull
  requests name internal work by ticket number only (PER-12345). They hold no internal hostnames,
  links, paths or private repository names, no customer names and no agent session links.
- **No secrets in logs or output.** Never log an API key, a token or a whole configuration. Fake
  keys in tests and docs start with `permit_key_FAKE`.
- **No test reaches the Permit cloud** or any other service. Tests use local servers and stand-ins.
- **No test skips.** `test.sh` fails when one does, or when none ran.
- **No documentation of what does not exist.** Docs say what the code does now, in plain words.
- **Zero warnings.** Fix a finding; when it is wrong, ignore that one rule on that one line and say
  why.
- **Dependencies are a cost.** Justify each new one. Requirements of tools go into `tools/go.mod`,
  never into the root module.
- The module path ends in `/v2`, which Go requires of a module with `v2` release tags.
