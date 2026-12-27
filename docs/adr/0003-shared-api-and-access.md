# Share one HTTP API while separating browser and automation permissions

The browser and external tools need the same transaction rules. Use one HTTP/JSON API with an OpenAPI contract and generated Go and TypeScript types. This adds generation tooling but avoids maintaining two API surfaces and manually synchronizing types. Only the supported integration operations carry an external compatibility commitment.

## Access boundary

Use standard OIDC for human authentication. Authentik group policies decide who may enter; Moneyrows validates the OIDC response and protects browser access with secure, HTTP-only session cookies and CSRF protection. This keeps identity policy in the existing provider without a hard-coded identity or application-managed group checks.

All admitted identities see the same data. Restrict the Authentik group accordingly. A group change may leave an existing session active until expiry. Revisit authorization and isolation before admitting independent users.

Use individually revocable, application-issued bearer tokens for automation. App-managed credentials avoid a shared deployment secret and the complexity of client credentials for simple scripts. Deny operations unless explicitly allowed by the [product access rules](../product.md#access-and-privacy).
