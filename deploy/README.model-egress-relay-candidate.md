# Personal HopsAPI relay candidate

**Not deployed.** This note configures no routes, Compose services, release flags, or production credentials. Do not modify the frozen accounts-only release to enable this candidate.

| Role | Candidate input | Network requirement (separate approval) |
| --- | --- | --- |
| Core | `CORE_MODEL_RELAY_ADDR` (canonical private numeric relay address and port), `CORE_MODEL_RELAY_NAME` (relay server DNS SAN) | Relay listener and independently reviewed Core resolver only; no direct provider egress |
| Model egress relay | `RELAY_ENABLED=1`, `RELAY_ADDR` (dedicated private numeric bind), `RELAY_EGRESS_POLICY=approved-presets-v1`, `RELAY_APPROVED_PRESETS=hops`, `RELAY_DENIED_CIDRS` | Allow listeners only from authorized Core; outbound only to its resolver and independently restricted approved provider TCP 443. No access to app data or management networks. |

Both roles require their **own** `CERT_FILE`, `KEY_FILE`, `PEER_CA_FILE`, `PEER_SHA256`, `DNS_ADDR`, `DNS_NAME`, `DNS_CA_FILE` and `DNS_SHA256`, using the role's `CORE_MODEL_RELAY_` or `RELAY_` prefix. `DNS_ADDR` is a canonical private IP with port 853. Pins are lowercase SHA-256 of peer leaf DER. Supply absolute operator-owned, read-only file paths; keep resolver trust separate from relay and vendor trust, and use independent resolver endpoints on each side. No public DNS fallback or automatic retry. The resolver must return direct A/AAAA answers for `hopsapi.com.` or authenticated matching SOA for NODATA; verify this before activation. A CNAME or differing selected IPs on the two sides closes the path.

Core additionally requires the existing public bearer registry, verified model master-key custody/recovery and an independently reviewed `CORE_MODEL_SERVICES_EGRESS_POLICY=approved-presets-v1`, `CORE_MODEL_SERVICES_APPROVED_PRESETS=hops` and `CORE_MODEL_SERVICES_DENIED_CIDRS`. `CORE_MODEL_SERVICES_TRANSPORT_ENABLED` (remote metadata) and `CORE_MODEL_SERVICES_INFERENCE_ENABLED` (one-shot inference) remain independently default-off. Do not mount model credentials or the master file in the relay. Use role-specific mTLS identities and plan coordinated pin rotation before deploying.

Build the separate process from `services/core` with `go build ./cmd/model-egress-relay`. An approved new image and private topology must still be prepared and qualified; the existing frozen production Dockerfile is not changed. Keep app/edge/DB/HTTPS and release locks unchanged while reviewing rollout. Failure disables the approved flags and rolls application/runtime configuration back without DB downgrade or restore.

Closure requires production-equivalent PostgreSQL + TLS integration, then an independently approved, bounded real HopsAPI test using a user-entered key. Verify model list, single billable request with no retries, and the same personal model in LiveTalking. The model output is reviewed on the page before sending speech text to the user-owned node. The node never receives the API key. Make sure no platform-model charge is created.
