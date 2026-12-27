# Keep submission identity across retries and permanent deletion

A lost response can leave the owner or an integration unsure whether a transaction was saved. Give each creation intent a client-generated submission key unique across the shared collection. This lets two identical purchases coexist while protecting retries after sign-in or token rotation.

## Consequences

Commit the key, a fingerprint of the normalized original inputs and the original transaction ID atomically with the transaction and any new counterparty in [SQLite](0002-sqlite-and-exact-money.md). A failed save consumes no key.

Authenticate and authorize every attempt under the [shared access rules](0003-shared-api-and-access.md). Compare retries with the original submission before checking current references. Matching inputs return only the original ID, even after edits, archival, trash or permanent deletion. Changed inputs conflict. A replay neither reveals current state nor recreates a removed transaction.

Retain this minimal submission record indefinitely and never reuse transaction IDs. Expiring keys would let a late retry recreate a permanently deleted transaction. A fingerprint avoids retaining a second copy of the financial fields but still leaves sensitive metadata to protect. Revisit the uniqueness boundary before admitting independent users.

See the [submission identity resolution](https://github.com/nreymundo/moneyrows/issues/8#issuecomment-8125421772) for comparison and recovery behaviour.
