# ADR 0002: Authorization is data, and governs response bodies by field tags

## Decision

- Roles and their permissions live in `roles` / `permissions` / `role_permissions`. A role is per event
  (`event_members.role`).
- `authz.EventScope` resolves the caller's role on `{eventID}` once per request (non-members get 404).
- Each route declares the permission it needs in **one table** in `app.Router` (`need("session.write")`).
  Permissions that depend on the body (inviting someone *as admin*) call `authz.Check` with a
  permission name built from data (`invitation.create.<role>`), not a role comparison.
- Response structs tag sensitive fields: `Members []Member \`perm:"member.read"\``,
  `Email *string \`perm:"member.email.read"\``. `authz.Respond`, the only success writer, deep-copies
  the value and zeroes every field the caller's permissions do not grant (fields are `omitempty`, so
  they vanish rather than appear as `null`).

Adding a role = inserting rows (`TestNewRoleIsDataOnly` adds an "usher" that can read the roster but
not emails, with no code change).

## Rejected alternatives

- **Role checks in handlers** (`if role == "admin"`). Every new role edits handlers; every new handler
  can forget a check.
- **Separate DTOs per role** (`AttendeeEvent`, `AdminEvent`). Correct by construction for the types that
  exist, but the mapping from role to DTO is a conditional per endpoint, and a new role needs new types.
- **Policy engine (OPA/Cedar).** Strong for complex policies; heavy for a role→permission table, and
  still needs a response-filtering story.

## Why

Two failure modes matter: forgetting to protect an endpoint, and leaking a field through an endpoint
that is correctly protected (an attendee may read an event; the event embeds the roster). Tags put the
rule next to the field, so a new endpoint that embeds `Person` inherits the email rule automatically.

Known limits: redaction is reflection-based (cost per response; fine at this scale), the default for an
untagged field is *visible*, and a handler that bypassed `Respond` would bypass redaction. `TestHandlersOnlyWriteThroughRespond`
fails the build if any handler writes a body another way. It is a source scan, so it is a tripwire,
not a proof.
