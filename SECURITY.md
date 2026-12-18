# Security & Code Signing Policy

## Supported Versions

Only the latest release on the `main` branch receives security updates.

## Reporting a Vulnerability

Please report security issues privately via [GitHub Security Advisories](https://github.com/liostech/lioside/security/advisories/new) or email `ibrahim.hanif4529@gmail.com` with steps to reproduce.

## Code Signing Policy

- Official **lioside** release binaries are built exclusively from tagged commits on `main` via GitHub Actions (`.github/workflows/release.yml`).
- All published artifacts include SHA-256 checksums (`SHA256SUMS.txt`) and Ed25519-signed auto-updater manifests (`update-*.json`).
- **Windows code signing**: Free code signing for official open-source Windows releases is planned/provided via [SignPath.io](https://signpath.io/), with certificates by the [SignPath Foundation](https://signpath.org/).
- **Team roles**:
  - **Committers & Reviewers**: `liostech` repository maintainers (`@ibrahimhnif`).
  - **Approvers**: `@ibrahimhnif` (manual approval required before signing any release build).
- **Privacy**: `lioside` runs locally on your machine and does not collect telemetry, analytics, or user files. Optional network features (PlatformIO Registry search, optional `clangd` download, GitHub release update check, and user-configured AI providers) only connect when initiated by the user.
