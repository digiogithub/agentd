---
created_at: 2026-12-02T22:21:43.440578753Z
updated_at: 2026-12-02T22:21:43.440578753Z
---
# Team core package internal/team (AGED-US-0052)

Part of [[agentd/plans/team-channels_plan]] / [[design/team-channels]] §4-§6, §8, §9, §14. Date 2026-12-02. Not committed yet.

## What changed
New pure package `internal/team` (stdlib + `internal/proto` types only):
- keys.go: ES256 P-256 keys, strict canonical SPKI DER parse, `KeyID` (k + base32(sha256(SPKI))[:16]), `Sign` (randomized), `Verify`, b64url helpers.
- statement.go: canonical line statements (roster, review, confirm, force_release, ask/qhash), `TimeLayout` 2006-01-02T15:04:05Z strict, empty values written empty, empty text hashes sha256(""), `StatementHash` over statement bytes only, signed wrappers with flat JSON (fields + kid + sig), `VerifyStatement` checks kid == KeyID(pub).
- roster.go: body types (Device.Level strongbox|tee|se|software), validation (admin device only on admin member, limits: body 1 MiB, 256 members, 16 devices/hosts per member, 64 areas), `Chain` (VerifyGenesis, Accept with distinct errors older/equal/fork/gap/not-admin/body-mismatch, RestoreChain), ReviewersForArea (excludes observers, deviceless members, the owner), segment-prefix area matching.
- address.go: team: addresses, `ParseTarget` for team-relative targets (#c, @u, u/s, area:x).
- wire.go: hub ops/events, caps, delivery/outbound modes, ask states, limits; roster body on the wire = base64url of exact bytes.
- testdata/statements.json: deterministic (RFC 6979 in tests only) verification vectors for the Dart client.

Design doc updated: hello returns all roster versions after the caller's (chain refuses gaps); roster body b64url on the wire.

## Verification
Opus subagent (92% coverage); re-verified by coordinator: gofmt, vet, `go test -race ./internal/team/` ok, `go build ./...` ok; Chain.Accept reviewed (signer resolved from head roster admins).
