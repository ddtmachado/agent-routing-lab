# Security

## Scope and limitations

This is a local educational demo, not a production service or a supported
security boundary. Sample REST and A2A servers have no inbound authentication.
Tasks are ephemeral and the demo task store has no retention eviction.
Do not expose listeners to the Internet, process sensitive data, or assume TLS
alone makes the sample safe for public hosting.

Configuration allowlists, bounded requests, deadlines, redacted logs, and
non-replay after ambiguous sends reduce specific risks; they do not establish
production readiness. Keep Go and dependencies security-patched. CI checks known
reachable Go vulnerabilities, but scanner results are not a security guarantee.
Only the current development branch is maintained; no backport or response-time
commitment is offered.

## Reporting privately

Do not put exploit details, credentials, customer data, or sensitive logs in
public issues or PRs. If GitHub shows **Report a vulnerability** on the
repository's Security tab, use that private reporting route. Its availability
has not been confirmed for the current private repository.

During the private internal preview, use an existing approved private channel
to the repository owner. If you have no such channel and private reporting is
unavailable, request a private reporting route without disclosing the issue's
details. The owner must establish and verify that route before public launch.

Include affected revisions, a minimal sanitized reproduction, expected impact,
and any proposed mitigation. Never include a live token or production data.
If a credential has been exposed, revoke or rotate it first: deleting a file
or rewriting history does not invalidate the credential or remove copies.
