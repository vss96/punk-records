# ADR-0015: Reject Secrets on Store

- **Status**: Accepted
- **Date**: 2026-12-22

## Context

Agents write facts from whatever is in their session, which can include credentials. A stored secret is hard to take back: the text goes to an embedding provider that may be external, the fact is readable by anyone with the API key, and archiving or superseding keeps the row. `parseStoreFact` checked only the shape of a request.

## Decision

1. **Reject, don't redact.** A fact whose content, summary, tags, or metadata (keys and string values, at any depth) holds a secret is `ErrInvalidInput` (`400`). Nothing is embedded or stored.
2. **One check, applied in the service.** `domain.StoreFactInput.RejectSecrets` runs in `parseStoreFact`, which REST, both MCP transports, `punk store`, and `punk import` all go through. `punk import` also calls it up front, so a bad file stores nothing and `--dry-run` reports it.
3. **Only high-confidence patterns**, in two families:
   - **Issued credentials**: a prefix the issuer reserved for them plus a body of realistic length, and private key headers followed by key data. Samples that contain `example` or a run of `x` pass.
   - **URL passwords**: `scheme://user:password@host` is rejected unless the password opens nothing elsewhere or is not a password. That means every host is loopback or a documentation name (RFC 2606), or the password is a placeholder: a variable reference, a bracketed name, a mask, or a word such as `password`. A password equal to the user name is not exempt, because on a remote host it is a real, weak password.
4. **Errors name the field and the kind of secret, never the value**, and ask for a reference to where the secret lives. `punk import` errors no longer quote the start of a fact's content; they give its position.

## Rationale & Trade-offs

- **Pros**:
  - The agent learns at once what to change, and the stored fact stays accurate and useful.
  - Few false positives, so no setting to turn the check off is needed.
- **Cons / Trade-offs**:
  - It prevents accidents, not misuse. Bare passwords, JWTs, AWS secret access keys without their ID, and tokens without a distinctive prefix pass.
  - An AWS access key ID is not secret by itself. It is rejected because it is the only recognisable half of a pair usually pasted together, so a fact can't name a key by its ID.
  - Some Google `AIza` keys, such as Firebase web keys, are public by design and are rejected too: the format doesn't tell them apart.
  - Single-label hosts such as a Compose service name (`@postgres:5432`) are not exempt, since they are also how real intranet hosts are named.
  - Facts stored earlier are not scanned, and search queries, which also go to the embedding provider, are not checked.
  - Formats change. The list needs an edit when an issuer adds one.

## Alternatives Considered

- **Redact and store**: stores a fact with a hole in it, and the agent may not notice. A redaction that misses part of a secret is silent.
- **Generic rules** (`password=`, high entropy): reject commit hashes, digests, and prose about configuration.
- **A scanning library or a configurable pattern list**: a dependency or a setting for a list that fits on a page.
- **Check in each transport**: easy to forget in the next one.
- **Stripe test keys, JWTs, Google `AQ.` auth keys**: left out. The first reach only a sandbox, the second are often expired or public samples, and Google does not document the format of the third.

## References

- [`internal/domain/secret.go`](../../internal/domain/secret.go), [`internal/service/request.go`](../../internal/service/request.go)
- Formats: [GitHub](https://github.blog/engineering/behind-githubs-new-authentication-token-formats/) and its [stateless installation tokens](https://github.blog/changelog/2026-10-02-stateless-github-app-installation-tokens-rolled-out/), [GitLab](https://docs.gitlab.com/security/tokens/), [npm](https://github.blog/security/announcing-npms-new-access-token-format/), [AWS](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_identifiers.html), [Slack](https://docs.slack.dev/authentication/tokens/), [Stripe](https://docs.stripe.com/keys), [PEM (RFC 7468)](https://www.rfc-editor.org/rfc/rfc7468)
- The idea of screening memories for secrets comes from [claude-mem](https://github.com/thedotmack/claude-mem). No code or patterns were taken from it.
