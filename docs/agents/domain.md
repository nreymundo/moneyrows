# Domain documentation

Moneyrows uses a single domain context. Before exploring the repository, read the root `GLOSSARY.md` and the records in `docs/adr/` relevant to the task. If either is absent, proceed silently. Create them only as terms or decisions are approved for documentation.

## Terminology

Use the glossary's preferred terms consistently in discussion, issues, code, tests and documentation. Check for an existing term before introducing a synonym. Raise genuine gaps during domain modelling.

## Architecture decision records

Record consequential architectural decisions and their rationale in `docs/adr/NNNN-short-title.md`, numbered sequentially from `0001`. Use the domain-modeling skill's conventions when available.

If a proposal conflicts with an ADR, cite the record and explain the evidence for reopening it. Preserve the history when a later decision supersedes it.
