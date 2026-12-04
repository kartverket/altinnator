# AGENTS.md

Kubernetes operator that keeps Kartverket's resources in Altinn's Resource Registry in sync with custom resources
written by teams. See [README.md](README.md) for what it is, and [CONTRIBUTING.md](CONTRIBUTING.md) for how to run,
test and lint it.

## Resources

- Two kinds, both in `altinnator.kartverket.no/v1alpha1`: `MaskinportenSchemaResource` and `GenericAccessResource`,
  one for each Altinn resource type. Teams write them directly, and they aren't tied to Skiperator or other parts of
  SKIP.
- The spec stays close to Altinn's API. Leave out, or make optional, what a team doesn't need to set, and let
  Altinnator fill in what is the same for every resource.
- The custom resource is the source of truth for the fields it has: Altinnator reads the resource from Altinn and
  overwrites changes made there to those fields. Fields the custom resource doesn't have are left as Altinn has them.
  The policy is read too, and set again when it differs.
- Altinn is read again when the spec has changed, the last sync (`status.synchronizationTime`) is more than 7 days
  old, or the resource has the `altinnator.kartverket.no/resync` annotation. A resource in sync is looked at every
  8 hours to check this. The annotation is removed once the sync succeeds or Altinn will never take the resource as
  it is, and kept while a sync that may succeed is tried again.
- A resource Altinn will never take as it is (Ready reason `Rejected`, `Taken` or `Withdrawn`) isn't looked at
  again until its spec or annotations change, or Altinnator restarts.
- Every `MaskinportenSchemaResource` gets the same fixed policy. Policies for `GenericAccessResource` are not decided
  yet.
- A webhook refuses a new `MaskinportenSchemaResource` whose `resourceId` another one in the cluster uses.

## Altinn

The Resource Registry's source is in [Altinn/altinn-auth](https://github.com/Altinn/altinn-auth/tree/main/src/apps/Altinn.ResourceRegistry).
Check it rather than Altinn Studio when it matters how Altinn behaves.

- We choose a resource's id, and it's unique across all of Altinn (`^[a-z0-9_-]{4,}$`). Creating one that exists
  gives 409.
- Delete is refused in PROD, so removing a resource means withdrawing it (`status: Withdrawn`, not visible, not
  delegable). Its id can never be used again.
- PUT replaces the whole resource, and even an unchanged PUT makes a new version, so compare before writing.
- PUT refuses a resource without `contactPoints`, though POST takes one, so always send the list, empty if need be.
- PUT checks only the owner named in the new resource, not the one it replaces, so read the resource before writing.
- Altinn can't tell Kartverket's teams apart: one token may change every Kartverket resource.
- 400, 401, 403, 404, 409 and 412 never succeed on retry. 503 and network errors may.
- A policy is XACML, sent as a file. Altinn answers bad XML with 500, and returns the file as it was sent.
- `internal/altinnmock` plays the parts of Altinn that Altinnator calls, and keeps state, so tests can show that
  Altinnator leaves a matching resource alone, corrects a change made in Altinn and withdraws a resource. It is ported
  from altinn-management's mock. Keep it to what Altinnator and Texas call, and fix it when Altinn's source shows
  Altinn behaves differently. It also plays Maskinporten for Texas (`/token`, `/jwk` and its well-known metadata),
  with tokens that have no signature. `cmd/altinnmock` serves it on port 8090, and `mise run deploy` and
  `mise run compose:up` run it in kind as the Service `altinn-mock` (`config/altinnmock`). For Altinnator on your
  host, `compose.yaml` runs Texas, and both reach the mock through a port-forward. In tests, `internal/texastest`
  starts Texas in Docker against it.
- Besides Altinn's routes, the mock has `PUT /mock/resource/{id}` and `PUT /mock/resource/{id}/policy`, which do what
  `SetResource` and `SetPolicy` do, without a token. They are for the chainsaw tests in `test/chainsaw`, which change
  Altinn with them like a change made in Altinn Studio. The tests reach the mock in kind through the API server's
  service proxy, so they need no port-forward, and they use their namespace as the resource id, since the mock keeps
  every resource until it restarts.
- The Texas image is pinned once, by tag and digest, in `config/manager/kustomization.yaml`. `internal/texastest` and
  `mise run compose:up` read it from there, so bump it only there.

## Conventions

- Validate no more than Altinn does, and take what Altinn returns as it is, without filling in defaults.
- Comment only a reason the code cannot show.
- Never log tokens or keys.
- Update `README.md` and `AGENTS.md` in the same PR as a change that affects them.
