# Routing Contract

Input:

```yaml
task:
  request: "..."
  complexity: C0-C4
  risk: R0-R4
  has_security_impact: false
  has_data_impact: false
  has_production_impact: false
  is_destructive: false
  is_breaking_change: false
```

Output:

```yaml
route:
  mode: DIRECT|LITE|FULL|COLLAB
  workflow:
    - stage
  approvals:
    - gate
  reasons:
    - explanation
```

## Routing principles

1. Safety overrides speed.
2. Lower complexity does not override high risk.
3. R4 always requires human approval.
4. Production and destructive actions always require explicit approval.
5. If uncertain, escalate.
