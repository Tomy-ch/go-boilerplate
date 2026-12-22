---
status: accepted
date: 2026-12-23
deciders: [maintainers]
tags: [deploy, security, supply-chain]
---

# ADR-0115: Isolate release-image signing from the privileged build

## Status

accepted

## Context

The deployment workflow builds the runtime image with the Buildx Docker container driver,
which requires a privileged BuildKit container. The runner hardening policy allows the
build job to retain sudo for that reason. The image integrity policy requires a keyless
signature, build provenance, and an SBOM attestation for the pushed digest.

## Decision

Run the privileged build and the keyless signing steps in separate jobs. The build job
keeps registry write access to publish the runtime image. The signing job runs without
sudo, holds its own registry authorization, and holds the OIDC and attestation permissions
for the three integrity records.

The build passes its SHA-256 digest to the signing job. The signing job validates its
format and takes the image name from the workflow's registry settings. All three integrity
records use that subject. The deployment job depends on successful signing and attestation.

## Consequences

### Positive Consequences

- The runner that builds and pushes the image has no OIDC or attestation write permission.
- The three integrity records refer to the exact runtime image published in that run.

### Negative Consequences

- Signing requires a second runner and its own registry login.
- The PR checks validate the workflow and egress declaration. Registry, OIDC, and
  attestation behavior are verified during a deployment-branch run.

## Alternatives Considered

### Sign inside the build job

This shares registry authentication and avoids a runner transition, while requiring
BuildKit's privileged execution and signing authority in the same job.

### Keep matrix outputs for the single runtime target

A second target would be able to overwrite the same digest output. A multi-target
deployment needs a distinct digest and signing result for each target.

## Notes

- [ADR-0093 (multi-layer-security-scanning)](0093-multi-layer-security-scanning.md)
  defines runner hardening and its exceptions. This decision narrows the deploy build job's
  permissions; the general short-lived credential policy and Scorecard's exception still apply.
- [ADR-0105 (release-image-supply-chain)](0105-release-image-supply-chain.md) defines the
  three integrity records. This decision places them on a separate runner.
