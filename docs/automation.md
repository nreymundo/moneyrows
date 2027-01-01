# Automation API v1

In **Integration tokens** (desktop sidebar or mobile navigation menu), issue a separate token for each client and save its one-time secret in a secret store. Use HTTPS and send `Authorization: Bearer <secret>` on every request. Omit browser cookies and CSRF headers. Keep credentials, keys, payloads and responses out of logs. Tokens remain valid across logout, restart and identity-provider group removal until explicitly revoked. To rotate, issue a replacement, switch the client, then revoke the old token.

After [database recovery](snapshots.md#recovery), replace every integration token and reconcile uncertain submissions before resuming retries.

Only the two operations marked `x-moneyrows-automation: true` in [OpenAPI](../api/openapi.yaml) carry the external v1 guarantee for authentication, payloads, errors and retries. Clients should ignore additional response fields. Breaking changes require a new API version. History, search, reports, changes to existing records and administration are browser-only.

## Discover and submit

`GET /api/v1/categories` returns active categories in group and normalized-name order, for example:

```json
{"categories":[{"id":"d290f1ee-6c54-4b01-90e6-d701748f0851","name":"Groceries","group":"expense"}]}
```

Use the stable ID. Income requires an income category, expense and refund use expense, and investment contribution and withdrawal use investment.

For each new purchase or other creation intent, generate a random UUIDv4. **Persist the key and exact request body securely before sending**, so a restart or credential change can resume the same submission. Separate purchases always get fresh keys, even when identical.

```http
POST /api/v1/transactions
Authorization: Bearer <secret>
Content-Type: application/json
Idempotency-Key: 4a8f1374-f661-4f42-8c63-5155dfd5877b

{"type":"expense","amount_cents":1250,"currency":"EUR","transaction_date":"2026-01-15","category_id":"d290f1ee-6c54-4b01-90e6-d701748f0851","counterparty_name":"Example Market"}
```

Supply the local calendar date explicitly, integer EUR cents and a name. Omit optional notes when absent. The server reuses or creates a counterparty privately; `counterparty_id` always fails before lookup. See OpenAPI for the five type strings, bounds, normalization and 65,536-byte JSON limit.

## Handle the outcome

- `201` means committed; `200` means replayed. Both return only the original ID, e.g. `{"id":"fa764baa-bb26-41b9-bdba-30c04a27885a"}`. Record success and retire the pending request. This confirms original persistence even after an edit or deletion. Keys are collection-wide, case-insensitive and retained indefinitely.
- On timeout, lost response or `5xx`, creation may have committed. Retry identical inputs with the original key, including after a restart. Bound retries for both operations, e.g. wait 1, 2, 4 and 8 seconds, then stop and retain the pending submission for review.
- `401`: replace invalid or revoked credentials before retrying. `403`: stop and report denied access. `429`: respect `Retry-After` (seconds or HTTP date) and the retry budget. Preserve any uncertain submission across these failures.
- `409 idempotency_conflict`: stop and reconcile the changed inputs. Never silently substitute a new key.
- Read `application/problem+json` by `code` and `errors[].field`/`code`. Correct definitive `400`, `413`, `415` or `422` failures before resubmitting. Validation consumes no key. For `category_id: invalid_category`, refresh the active list: the reference may be absent, archived or incompatible.
