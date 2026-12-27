# Moneyrows

This is the canonical guide for agents working in this repository. Apply it throughout discovery, planning, design, implementation and review.

## Engineering Principles

### Judgment and scope

- Distinguish confirmed requirements from assumptions, recommendations and deferred decisions. Ask one question at a time when clarification matters.
- Evaluate proposals on their merits. Challenge assumptions with evidence, explain consequential trade-offs before deciding and recommend an approach.
- Keep changes within the requested scope. Leave unrelated work untouched unless correctness requires a change; explain the dependency.
- Respect recorded decisions. When new evidence warrants reconsideration, identify the affected decision and explain why it should change.

### Simplicity and architecture

- Choose the simplest proven approach that meets current needs. Optimize for readability, maintainability and ease of operation.
- Prefer composition and explicit behaviour. Extract shared logic when it represents the same rule; let incidental similarities evolve independently.
- Add layers or extension points only for known requirements. Measure before optimizing.
- Weigh each dependency's concrete benefit against its maintenance, security and operational costs.

### Implementation

- Write idiomatic, self-explanatory code consistent with nearby conventions. Avoid dead code and unnecessary boilerplate.
- Use comments to explain non-obvious intent, constraints and trade-offs.
- Handle failures explicitly. Consider how errors and partial operations affect security, data integrity and reliability.

### Testing and verification

- Test observable behaviour, business rules, invariants and meaningful failures at the level that provides confidence most directly.
- Prioritize risk over coverage targets. Avoid tests of framework behaviour, trivial plumbing or internal call sequences.
- Hold tests to production code standards. Keep them deterministic, isolated and maintainable; use mocks sparingly.
- Verify changes before reporting completion. State what was checked, what remains unverified and any uncertainty or limitations.

### Documentation

- Give each concern one authoritative home. Link to it and update it when behaviour or decisions change.
- Keep guidance concise, accurate and actionable. Document reasoning that readers cannot infer from the code.

## Agent skills

### Issue tracker

Use GitHub Issues for specs and tickets. Before working with issues, read [issue tracker conventions](docs/agents/issue-tracker.md).

### Triage labels

Use the [default triage labels](docs/agents/triage-labels.md) when classifying issues or changing their readiness.

### Domain docs

This repository has one domain context. Before exploring, designing or reviewing changes, read [domain documentation conventions](docs/agents/domain.md) for glossary usage and architecture decision records.

### Development workflow

When branching, committing, opening pull requests, reviewing changes or handling releases, read [development workflow conventions](docs/agents/development-workflow.md).
