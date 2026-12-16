# Security Policy

## Supported Versions

Security fixes are provided for the latest minor release.

| Version | Supported |
| ------- | --------- |
| 0.2.x   | Yes       |
| < 0.2   | No        |

## Reporting a Vulnerability

Please do **not** disclose security issues in public issues, discussions, or pull requests.

**Preferred:** use GitHub private vulnerability reporting from the
[Security tab](https://github.com/cyber-pnl/git-purge/security) →
**Report a vulnerability**.

If private reporting is unavailable, open a minimal public issue asking for a
private communication channel. Do not include technical details, proof-of-concept
code, or affected paths in that issue.

Please include:

- affected version (`git-purge version`)
- operating system and architecture
- steps to reproduce
- impact (for example: unmerged branch deletion, command execution, secret exposure)
- any suggested fix or mitigation

What to expect:

- acknowledgment within 3 business days
- initial assessment within 10 business days
- coordinated disclosure once a fix is available; reporters are credited on request

## Security Model

git-purge is a local CLI that removes Git branches. Safety failures are treated
as security issues.

- **No unmerged work is deleted.** Classification is conservative: only
  `MERGED`, `SQUASH_MERGED`, or `GONE` branches become candidates. Anything
  ambiguous, including `ACTIVE_UNMERGED`, is kept.
- **Protected branches.** `main`, `master`, `dev`, and the current branch are
  always protected; `--protect` adds custom patterns.
- **Audit trail.** Before every deletion, the full branch SHA is written to
  `.git-purge/`, and the log directory is added to the project's `.gitignore`
  automatically.
- **Remote deletion is opt-in and exact.** With `--delete-remote`, the remote
  branch is deleted only when the local branch is merged and the remote tip is
  the exact same commit. Diverged remotes are left untouched.
- **No telemetry.** git-purge collects and transmits no data. It shells out to
  the local `git` binary; the only network operations are those performed by
  `git` itself (`ls-remote` and `push --delete`) when remote cleanup is enabled.
- **No stored credentials.** git-purge never reads or writes Git credentials; it
  relies on your existing Git configuration and SSH agent.
- **Verified self-upgrade.** `git-purge upgrade` downloads releases over HTTPS
  and verifies the archive against the published `checksums.txt` before
  replacing the current binary.

## Scope

In scope:

- deletion of unmerged or protected branches (data loss)
- arbitrary command or code execution
- leakage of secrets, tokens, or repository data
- tampering with release artifacts or CI workflows

Out of scope:

- issues that require an already-compromised machine, shell, or `git` binary
- vulnerabilities in third-party dependencies with no practical impact on
  git-purge (please report those upstream as well)
- branches deleted before git-purge runs
- social engineering

## Dependency and Supply-Chain Security

- Every push and pull request runs [Trivy](https://trivy.dev) over dependencies,
  secrets, and misconfigurations. Findings are uploaded as SARIF to the
  [Security tab](https://github.com/cyber-pnl/git-purge/security/code-scanning),
  and CI fails on any fixable `CRITICAL` or `HIGH` issue.
- Releases are built from tagged commits by GitHub Actions with GoReleaser.
  `checksums.txt` is published with every release; verify downloads with
  `sha256sum -c checksums.txt`.

Thank you for helping keep git-purge safe.
