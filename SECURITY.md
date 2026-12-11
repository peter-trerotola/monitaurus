# Security policy

## Supported versions

monitaurus is a single binary with no server component and no long-lived
install. Security fixes go onto the latest release line; please reproduce
against the latest tag (or `main`) before reporting.

## Reporting a vulnerability

**Please do not open a public issue for a security problem.**

Report privately through GitHub's private vulnerability reporting:

> [Open a draft security advisory](https://github.com/peter-trerotola/monitaurus/security/advisories/new)

That form is the preferred channel — it creates a private thread with the
maintainer and a place to coordinate a fix and a CVE if one is warranted. If
you cannot use it, email <peter.trerotola@gmail.com> with "monitaurus security"
in the subject.

A useful report includes:

- what the binary did versus what you expected,
- the command line that triggers it, **with every credential redacted**,
- the version (`monitaurus version`) and the OS/architecture,
- the impact as you see it, and a proof of concept if you have one.

Expect an acknowledgement within a few days. Please give the maintainer a
reasonable window to ship a fix before disclosing publicly.

## Threat model

monitaurus's threat model — what it defends against, what it explicitly does
not, how credentials are passed (never as an argv element), the credential
reference schemes, what redaction covers and where it stops, and what the
`--resumable` on-disk state contains — is documented in full in
**[docs/security.md](docs/security.md)**. Read that before reporting; a
behaviour described there as intentional is a design decision rather than a
vulnerability, though an argument that the decision is wrong is still welcome
as an issue.

Areas where a report is especially valuable:

- a credential reaching argv, the process environment of a child, stdout, or
  the resumable state file,
- redaction failing to cover a value it claims to cover,
- a source following something it should not — a redirect, a symlink, an
  untrusted server-supplied path,
- untrusted event payloads influencing control flow rather than being treated
  as data.
