# ZoikoTax documentation estate

Generated from [`register.yaml`](register.yaml) and [`requirements.yaml`](requirements.yaml) by `docs/tools/check_registry.py --write-index`. Do not edit by hand — CI fails if this file and the register disagree.

| Document | Title | Class | Tranche | Version | Status | Owner | Review due | Requirements |
|---|---|---|---|---|---|---|---|---|
| `ZTAX-STR-003` | Global Strategic Blueprint | C | EXISTING | — | EFFECTIVE | Executive Strategy | — | — |
| `ZTAX-STR-002` | Global Strategic Blueprint (prior) | C | EXISTING | — | SUPERSEDED | Executive Strategy | — | — |
| `ZTAX-ARCH-001` | Global Backend Architecture | C | EXISTING | 2.0 | EFFECTIVE | CTO / Chief Architect | — | 2 PROPOSED |
| `ZTAX-GOV-001` | Documentation Estate & Specification Governance | C | F0 | 3.0 | DRAFT | CTO + CCRO | 2026-12-11 | 1 PROPOSED |
| `ZTAX-PRD-000` | Global Product Charter & Scope Boundary | C | F0 | 1.0 | DRAFT | CPO | 2026-12-11 | 50 PROPOSED |
| `ZTAX-DOM-001` | Canonical Domain Model, Data Model & Lifecycles | C | F0 | 1.0 | DRAFT | Chief Architect | 2026-12-11 | 70 PROPOSED |
| `ZTAX-CONT-001` | Global Tax & Regulatory Content / Country Pack Standard | C | F0 | 1.0 | DRAFT | CCRO | 2026-12-11 | 93 PROPOSED |
| `ZTAX-EVID-001` | Evidence Ledger, Replay, Retention & Legal Hold | C | F0 | 1.0 | DRAFT | Chief Architect + GC | 2026-12-11 | 131 PROPOSED |
| `ZTAX-LEG-001` | Legal, Liability & Regulatory Posture | C | F0 | 1.0 | DRAFT | General Counsel | 2026-12-11 | 104 PROPOSED |
| `ZTAX-SRC-001` | Content Sourcing, Licensing & Redistribution | C | F0 | 1.0 | DRAFT | CCRO + GC | 2026-12-11 | 107 PROPOSED |
| `ZTAX-SEC-001` | Security, IAM, Tenant Isolation & Residency | C | F0 | 1.0 | DRAFT | CISO | 2026-12-11 | 136 PROPOSED |
| `ZTAX-PRIV-001` | Privacy Engineering & Situs Evidence Handling | C | F0 | 1.0 | DRAFT | DPO + Chief Architect | 2026-12-11 | 121 PROPOSED |
| `ZTAX-AIGOV-001` | AI Governance, Model Risk & Authority Boundary | C | F0 | 1.0 | DRAFT | CTO + CCRO + GC | 2026-12-11 | 108 PROPOSED |
| `ZTAX-CLS-001` | Telecom Product Ontology & Dual Classification | S | F1 | 1.0 | DRAFT | Head of Content Engineering | 2026-12-11 | 124 PROPOSED |
| `ZTAX-DET-001` | Global Tax Determination Engine | S | F1 | 1.0.0-draft | DRAFT | Head of Determination | 2026-12-22 | 38 PROPOSED |
| `ZTAX-JUR-001` | Jurisdiction, Situs & Place-of-Supply | S | F1 | 1.0.0-draft | DRAFT | Head of Determination | 2026-12-22 | 27 PROPOSED |
| `ZTAX-OBL-001` | Responsibility & Regulatory Obligation Engine | S | F1 | 1.0 | DRAFT | Head of Obligations | 2026-12-11 | 142 PROPOSED |
| `ZTAX-FIN-001` | Fiscal Document Lifecycle, Tax Control Subledger & Reconciliation | S | F1 | 1.0 | DRAFT | Head of Finance Systems | 2026-12-11 | 123 PROPOSED |
| `ZTAX-INT-001` | Global API, Event, Webhook, SDK & Integration Contracts | S | F1 | — | PROPOSED | Head of Platform | — | 1 PROPOSED |
| `ZTAX-NFR-001` | Non-Functional Requirements, Capacity, Availability & Resilience | S | F0-F1 | — | PROPOSED | Chief Architect | — | — |
| `ZTAX-QA-001` | Verification, Golden Testing & Certification Standard | S | F1 | — | PROPOSED | Head of Quality Engineering | — | 120 PROPOSED |
| `ZTAX-AI-001` | ZoikoTax Intelligence Fabric Architecture | L | F1 | — | PROPOSED | Head of AI | — | 19 PROPOSED |
| `ZTAX-COMP-001` | Global Compliance Operations | S | F2 | — | PROPOSED | Head of Global Compliance | — | 131 PROPOSED |
| `ZTAX-REM-001` | Remittance & Funds Control | S | F2 | — | PROPOSED | GC + Head of Compliance | — | 126 PROPOSED |
| `ZTAX-CTC-001` | Global E-Invoicing & Continuous Transaction Controls | S | F2 | — | PROPOSED | Head of Global Compliance | — | — |
| `ZTAX-SHD-001` | Shadow Assurance | S | F2 | — | PROPOSED | Head of Product | — | 116 PROPOSED |
| `ZTAX-MIG-001` | Migration, Historical Conversion & Customer Onboarding | S | F2 | — | PROPOSED | Head of Delivery | — | 118 PROPOSED |
| `ZTAX-UX-001` | Application, Portal, Roles & Workflow Architecture | L | F2 | — | PROPOSED | Head of Design / Product | — | — |
| `ZTAX-DEVOPS-001` | Platform Engineering, DevSecOps, Release & Operations | L | F2 | — | PROPOSED | Head of Platform/SRE | — | — |
| `ZTAX-COM-001` | Commercial Entitlements, Licensing & Usage Enforcement | S | F2 | — | PROPOSED | CPO + Commercial | — | — |

## Summary

30 documents: 15 DRAFT, 2 EFFECTIVE, 12 PROPOSED, 1 SUPERSEDED. 2008 registered requirements.

## Open gaps

| Document | Kind | Owner | Due | Issue |
|---|---|---|---|---|
| `ZTAX-STR-003` | VERIFY | Executive Strategy | 2026-12-11 | Existing baseline not held in this repository. Version, approvers, publication hash and effective date are not yet registered. Escalated under ZTAX-CTO-RECON-001 (ZTAX-EXC-2026-0002). |
| `ZTAX-ARCH-001` | VERIFY | CTO / Chief Architect | 2026-12-11 | Existing baseline not held in this repository. DOM-001 declares a hard dependency on it; the v2.0 approvers, publication hash and effective date are not yet registered, and the stack it prescribes is disputed (ZTAX-EXC-2026-0003). Escalated under ZTAX-CTO-RECON-001 (ZTAX-EXC-2026-0002). |
| `ZTAX-ENG-RESET-001` | MISSING_SOURCE | Lead Engineer | 2026-12-11 | Cited by ZTAX-CTO-REQ-REVIEW-001 and docs/engineering-reset-status.md as the source of the stack guidance and first-slice acceptance script; no copy is held in this repository. |
| `ZTAX-ENG-020` | MISSING_SOURCE | Lead Engineer | 2026-12-11 | Document 20 (release control, G0-G4) is cited by ZTAX-CTO-REQ-REVIEW-001 §09; no copy is held in this repository, and Engineering Documents 01-19 are not identified at all. |
| `ZTAX-MASTER-SPEC` | MISSING_SOURCE | CTO / Chief Architect | 2026-12-11 | 611 requirements (QA, COMP, REM, SHD, MIG) cite requirement registers "in the Master Specification", which is not held in this repository; their text cannot be crosswalked to source (ZTAX-EXC-2026-0005). |
| `ADR-0001` | MISSING_SOURCE | CTO / Chief Architect | 2026-12-11 | The ADR set (ADR-0001 to ADR-0020) is held in the estate workspace outside this repository (README.md). None of the twenty signed copies, their approvals or supersession history is registered here; every ADR is UNVERIFIED. This gap stands for the set (ZTAX-EXC-2026-0004). |

## Architecture decision records

Cited by this repository. `UNVERIFIED` means the signed copy is not held here and its content is unconfirmed; the subject is what the repository cites it for, not its title.

| ADR | Status | Cited for | Owner | Signed copy |
|---|---|---|---|---|
| `ADR-0001` | UNVERIFIED | Fiscal numeric representation: no float64 reachable from a fiscal value, NUMERIC bound to apd, apd vendored | CTO / Chief Architect | not in repository |
| `ADR-0002` | UNVERIFIED | Decimal runtime: arithmetic context, rounding policies decoded from content, largest-remainder allocation | CTO / Chief Architect | not in repository |
| `ADR-0003` | UNVERIFIED | Append-only storage, supersession and as-of reads | CTO / Chief Architect | not in repository |
| `ADR-0004` | UNVERIFIED | Accumulators and threshold contributions | CTO / Chief Architect | not in repository |
| `ADR-0005` | UNVERIFIED | Rule execution model: typed IR, bundle load and the deterministic evaluator | CTO / Chief Architect | not in repository |
| `ADR-0006` | UNVERIFIED | Governed model gateway and circuit breakers | CTO / Chief Architect | not in repository |
| `ADR-0007` | UNVERIFIED | Pure domain packages and layering | CTO / Chief Architect | not in repository |
| `ADR-0008` | UNVERIFIED | Persistence: pgx, the NUMERIC codec, the cell schema and migrations | CTO / Chief Architect | not in repository |
| `ADR-0009` | UNVERIFIED | Regional cell topology and the authority adapter boundary | CTO / Chief Architect | not in repository |
| `ADR-0010` | UNVERIFIED | API contract and generated wire types | CTO / Chief Architect | not in repository |
| `ADR-0011` | UNVERIFIED | Canonicalization, digests and sealing | CTO / Chief Architect | not in repository |
| `ADR-0012` | UNVERIFIED | Identifiers | CTO / Chief Architect | not in repository |
| `ADR-0013` | UNVERIFIED | Idempotency | CTO / Chief Architect | not in repository |
| `ADR-0014` | UNVERIFIED | Transactional outbox and event transport | CTO / Chief Architect | not in repository |
| `ADR-0015` | UNVERIFIED | Privacy classification and redaction | CTO / Chief Architect | not in repository |
| `ADR-0016` | UNVERIFIED | Error taxonomy | CTO / Chief Architect | not in repository |
| `ADR-0017` | UNVERIFIED | Secrets and key management | CTO / Chief Architect | not in repository |
| `ADR-0018` | UNVERIFIED | Verification tiers and golden vectors | CTO / Chief Architect | not in repository |
| `ADR-0019` | UNVERIFIED | Front end: no browser-side fiscal computation | CTO / Chief Architect | not in repository |
| `ADR-0020` | UNVERIFIED | Tenancy and authentication | CTO / Chief Architect | not in repository |

## Governance instruments

Reviews, directives, playbooks and release controls outside the GOV-001 primary-document scheme.

| Instrument | Title | Kind | Version | Issued | Stated status | Copy |
|---|---|---|---|---|---|---|
| `ZTAX-CTO-REQ-REVIEW-001` | Engineering Requirements Review & Approval Decision | REVIEW | 1.0 | 2026-11-25 | Conditional approval of direction; hold unconditional code approval. Recommendation for Founder/CTO ratification (proposed ID). | complete-info-docs/Zoiko_Tax_CTO_Requirements_Review.docx |
| `ZTAX-CTO-RECON-001` | Repository & Specification Reconciliation Directive | DIRECTIVE | 1.0 | 2026-11-25 | For Founder/CTO authorization and issue. Supplements, does not supersede, ZTAX-CTO-REQ-REVIEW-001. | complete-info-docs/Zoiko_Tax_Repository_Specification_Reconciliation_Directive.docx |
| `ZTAX-ENG-RESET-001` | Engineering Reset & Delivery Playbook | PLAYBOOK | 1.0 | 2026-10-15 | Unknown: no copy held in this repository. | not in repository |
| `ZTAX-ENG-020` | Market Activation, Production Readiness & Release Evidence (Document 20) | RELEASE_CONTROL | 1.0 | 2026-10-30 | Review candidate, not activation certificate (per ZTAX-CTO-REQ-REVIEW-001 [I3]). | not in repository |
| `ZTAX-MASTER-SPEC` | Master Specification (source of the QA, COMP, REM, SHD and MIG requirement registers) | SPECIFICATION_SET | — | — | Unknown: no copy held in this repository. | not in repository |
