# Classification Model

## Complexity

### C0 — Trivial
Examples:
- typo
- documentation wording
- formatting
- isolated non-behavioral change

### C1 — Small
Examples:
- localized bug fix
- small UI adjustment
- simple test addition
- isolated implementation change

### C2 — Moderate
Examples:
- feature touching several modules
- API behavior change with bounded scope
- meaningful UI feature
- database-backed behavior with limited migration impact

### C3 — Complex
Examples:
- cross-module feature
- architectural change
- significant integration
- complex data behavior
- broad regression surface

### C4 — System-level
Examples:
- major architecture
- distributed system changes
- large migration
- critical infrastructure
- high-impact platform changes

## Risk

### R0 — Low
No meaningful security, data, production, or compatibility concern.

### R1 — Normal
Ordinary development risk.

### R2 — Sensitive
Touches authentication, user data, external integrations, permissions, or meaningful compatibility.

### R3 — High
Significant security, financial, operational, data, or production consequences.

### R4 — Critical
Potentially irreversible, catastrophic, legally sensitive, or critical production impact.

## Classification rule

Do not classify based only on the number of files.

Consider:
- blast radius
- reversibility
- security
- data
- production impact
- public contracts
- external dependencies
- architecture
- user impact
