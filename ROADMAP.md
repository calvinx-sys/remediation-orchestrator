

# NVIDIA Remediation Orchestrator Roadmap

This roadmap outlines the initial direction for the NVIDIA Remediation
Orchestrator (NRO) as we support operators and tenants in their remediation
efforts.

## How to read this roadmap

The focus areas below describe the initial areas of development for NRO. We will
update the roadmap as we receive feedback from operators and tenants. Priority,
scope, and sequencing may change as feedback comes in during the public preview.

For current capabilities, see the [README](README.md) and the
[module catalog](MODULES.md), which records each module's lifecycle.

## Focus areas

| Focus area | Outcome |
| --- | --- |
| [Make the first deployment easier](#make-the-first-deployment-easier) | Operators can go from a fresh install to a first repair of their GPU nodes. |
| [Connect NRO with NVIDIA's resilience ecosystem](#connect-health-signals-to-repair-outcomes) | NRO has out-of-the-box integration with NVSentinel and NVIDIA Health Validation. |

### Make the first deployment easier

Shorten the path from a fresh install to a first automated repair on an
operator's own fleet. Provide examples that show how to use the built-in
simulator to test an end-to-end workflow before deploying NRO on a production
cluster. Improve the Kubernetes Helm chart deployment based on user feedback.

### Connect health signals to repair outcomes

Connect the systems that detect a fault with the systems that confirm a node is
healthy again.

- **Signal intake.** Start remediation workflows from
  [NVSentinel](https://github.com/NVIDIA/NVSentinel) health events and
  [Health Validation](https://github.com/dsx-ai-factory/health-validation)
  verdicts.
- **Validation before return.** Use Health Validation verdicts to decide whether
  a repaired node goes back into service.
- **Escalation with evidence.** When automation can't finish a repair, hand the
  node to an owner or a provider ticket with the diagnostics and history
  attached.

NRO acts on health signals; it does not produce them. Detection and health
judgment stay in NVSentinel and Health Validation, and the operator's scheduler
and ticketing systems remain the systems of record.

## Propose work or contribute

Comment on an existing issue to describe the operational problem, who it affects,
and the outcome you need. See [CONTRIBUTING.md](CONTRIBUTING.md) for
contributions and [GOVERNANCE.md](GOVERNANCE.md) for significant changes and
architectural proposals.

We update this roadmap when a focus area changes, is completed, or is retired.
Implementation progress is tracked in issues and pull requests.
