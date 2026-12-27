# Security Policy

## Supported Versions

Only the latest release receives security fixes. Older versions are not patched or backported.

## Reporting a Vulnerability

Please do **not** open a public issue for unpatched security vulnerabilities.

Send a private report with:
- Klyo Browser version and commit/tag (e.g. `v0.2.1`)
- Operating system and architecture (e.g. Linux Mint x86_64, Windows x64)
- Steps to reproduce or a minimal proof of concept
- Any relevant logs (redacting personal data, tokens, or local paths)

Contact: `oliverlarpee+github@gmail.com`

## Expectations

Klyo Browser is a personal/experimental project, so response and patch times are best-effort. Once a fix is ready, it will be published in a new tagged release with updated checksums.

## Scope Notes

- Primary runtime integration is Linux (GTK / WebKit2GTK); Windows builds are produced via automated CI workflows.
- Upstream rendering engine issues may belong to WebKit/GTK or the underlying OS packages.
