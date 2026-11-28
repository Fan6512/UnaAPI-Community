# Gateway deployment templates

This directory contains example configuration for a containerized gateway stack. Adapt the templates to the target environment and validate them before use; the files are not a deployment authorization or a statement that a particular environment is ready.

## Components

- `docker-compose.gateway.yml`: example gateway, Redis primary/replica, Sentinel, and HAProxy topology.
- `haproxy/haproxy.cfg.template`: authenticated Redis health checks and primary-only traffic routing.
- `redis/redis-node.conf.template`: Redis persistence, authentication, and replication settings.
- `redis/sentinel.conf.template`: Sentinel quorum and persistence settings.
- `.env.example`: non-secret configuration names and conservative defaults.

## Security requirements

1. Supply passwords, HMAC values, certificates, and other secrets through an external secret manager or protected files. Never commit real values.
2. Do not publish Redis or Sentinel ports to the public network.
3. Bind the gateway and local proxy endpoints to loopback unless a separately reviewed ingress design requires otherwise.
4. Use an explicitly managed Docker network for the upstream service. Do not expose upstream management interfaces to browsers or the public network.
5. Keep health checks fail-closed. Missing or invalid readiness state and unavailable authorization storage must not silently permit requests.
6. Do not put secrets in command-line arguments, build arguments, image layers, CI logs, or generated artifacts.

## Before deployment

- Pin container images by digest and verify their provenance.
- Review the fully interpolated Compose configuration without printing secret values.
- Verify file ownership and permissions for mounted secrets and persistent state.
- Confirm Redis/Sentinel/HAProxy topology and failure behavior against the intended fault domains.
- Validate readiness publication order, authentication, rate limits, and error responses.
- Test backup restoration, migration compatibility, monitoring, and rollback in a disposable environment.
- Do not claim high availability from a single-host topology. Place quorum members across independent failure domains when the target availability design requires it.

Build and deployment are separate operations. A successful CI build does not authorize deployment or prove that the target environment is ready.
