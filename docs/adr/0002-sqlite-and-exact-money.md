# Use embedded SQLite and integer minor units

One user's manual entries and reports need relational integrity and aggregation with little write contention. SQLite avoids operating a separate database server. Use SQL directly with sqlc for typed queries so financial aggregations remain inspectable; an ORM would obscure the SQL, and manual mapping throughout would add repetitive work.

Store and exchange each amount in integer minor units with an explicit currency code. SQLite has no native fixed-precision decimal type. Integer sums stay exact without floating-point errors or a separate decimal storage convention. Only EUR is accepted; carrying the code does not imply currency conversion.

## Consequences

- Run one active application replica on persistent storage with reliable filesystem locking and durability. Writes serialize. Revisit the database if actual concurrency or operational requirements warrant it.
- Convert amounts at presentation and entry boundaries. Derived averages and rates still require explicit rounding rules.
- Apply embedded, versioned SQL migrations automatically at startup, transactionally where supported. Brief downtime is acceptable, so no separate migration job is required. Fail safely on migration failure or an incompatible schema. Use forward migrations; recovery may require restoring a verified backup.
