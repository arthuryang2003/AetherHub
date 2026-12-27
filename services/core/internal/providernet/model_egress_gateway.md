# Model Egress Gateway — offline candidate

Platform billing requires the isolated gateway. The gateway requires explicit activation. Both sides need `approved-presets-v1`, independently reviewed deny CIDRs covering all owner ranges, pinned DNS endpoints and default-deny network policy.

| Built-in ID | Reviewed canonical base | Runtime profile |
| --- | --- | --- |
| `hops` | `https://hopsapi.com/v1` | Default or `official-text-v1` |
| `openai` | `https://api.openai.com/v1` | `official-text-v1` |
| `gemini` | `https://generativelanguage.googleapis.com/v1beta` | `official-text-v1` |

Set `CORE_MODEL_RELAY_PRESET_PROFILE` on Core and `RELAY_PRESET_PROFILE` on the relay to `official-text-v1` for independently approved OpenAI and Gemini egress. Custom or unknown targets and caller-supplied URLs are rejected before dialing.

## Protocol and trust

1. Core's frozen HTTP transport accepts an exact enabled registry preset/base. The opt-in wrapper binds that preset to a dedicated internal client with original vendor TLS, system roots in real use, fixed methods/paths, no redirects, and no direct fallback. Core independently obtains A and AAAA for the fixed FQDN. A single selected numeric result is pinned.
2. Core opens one TCP connection to an operator-pinned **numeric** gateway listener address. Outer TLS 1.3 requires role-correct PKI on each side, Core verifies gateway DNS SAN, each peer verifies an exact configured leaf certificate SHA-256, no resumption, and exact `aetherhub-model-gateway/1` ALPN. Use separate outer and vendor trust. Pin/cert rotation needs explicit coordination; there is no automatic acceptance of new pins.
3. After authentication, Core sends `AMG1`, one unsigned ID-length byte (1–8) and exactly that many bytes of canonical ID. There are no caller host, IP, port, path, credential or generic CONNECT fields. The relay checks its own policy before DNS. Both sides reject any invalid, private/special-use or operator-denied answer, more than 32 combined answers, ambiguous/partial failures, and empty combined results. Each runtime uses its own explicitly configured private DNS-over-TLS resolver. TLS 1.3 verifies the resolver's DNS name, CA chain and leaf SHA-256 pin. The client accepts direct same-owner A/AAAA records only; a successful empty answer requires a matching-zone SOA. CNAME, referrals, unauthenticated errors and ambiguous results fail closed. The adapter has synthetic tests but no production resolver has been approved or qualified.
4. The gateway sends one family byte (`4` or `6`) and a canonical 16-byte IP value (IPv4-mapped encoding for v4). Each peer selects lowest numeric IPv4, or lowest IPv6 if no IPv4. Core compares the exact canonical bytes to its independently pinned result and ACKs with one `0x01` byte only on equality. Different selected addresses, malformed handshakes, or lack of ACK fail closed with no gateway upstream dial. DNS/CDN divergence can reduce availability; there is no retry or direct fallback.
5. The relay examines the first nested ClientHello, checking exact policy-derived **visible** SNI and sole `http/1.1` ALPN. It neither answers with nested TLS bytes nor terminates vendor TLS. Only after those checks does it perform one numeric TCP dial to port 443, replaying the bytes consumed by its bounded read-only TLS parser and passing the rest opaquely. Core still verifies the vendor certificate against its existing trust and hostname policy. The relay cannot inspect encrypted HTTP authority/path/content or make assertions about encrypted fields or later TLS messages. Fixed HTTP paths are enforced by trusted originating Core, not by the tunnel; do not grant a general client the pinned Core credential or configure ECH on that Core transport.

## Bounds and non-goals

- One shared gateway pool of eight concurrent accepted connections, including pre-authentication. Saturated sockets close before TLS. Admission has a five-second deadline and total socket lifetime is 110 seconds. Pre-authentication framing uses Go's standard TLS limits. Nested ClientHello reads are capped at 32 KiB. Relay streaming permits at most 2 MiB per direction and tunnel, including nested ClientHello bytes in the upstream direction. The first EOF, error or bound closes both sockets.
- Core preserves shared request rate/concurrency limits plus a separate shared eight-slot gate for actual gateway DNS/admission/socket work, independent of request accounting. Canceled admission closes the socket promptly. The successful socket owns its slot until closed or its hard expiry.
- Tests use generated fixture identities, injected answers, in-memory connections and ephemeral loopback only. Their public-looking IPs are undialed numeric fixtures; successful paths dial only a local synthetic HTTPS server. This neither establishes live supplier reachability nor asserts production readiness. No real keys, requests, fees, provider qualification, network ACL changes or deployment.
