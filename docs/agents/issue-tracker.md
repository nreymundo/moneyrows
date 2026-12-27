# Issue tracker: GitHub

Use GitHub Issues in `nreymundo/moneyrows` for specifications and tickets. Before publishing, verify the target with `gh repo view --json nameWithOwner`. Resolve any mismatch before writing.

## Tracker operations

- Fetch a ticket with `gh issue view <number> --json number,title,body,labels,comments`. Include the discussion when interpreting scope.
- Find open work with `gh issue list --state open` and the relevant [triage labels](triage-labels.md).
- When authorized to publish, use `gh issue create`. Use `gh issue edit` to update labels and `gh issue comment` to record the resolution before closing.
- Use native GitHub sub-issues for parentage and issue dependencies for blockers. If unavailable, put `Part of #<parent>` and `Blocked by: #<number>` at the top of the child issue. Work is unblocked when every blocker is closed.

## Pull requests as a triage surface

**PRs as a request surface: no.**

## Issue traceability

Track features, fixes, refactors, infrastructure and consequential documentation changes in implementation issues, separate from Wayfinder decisions. All changes go through pull requests.

Typos, minor documentation corrections and explicitly requested routine maintenance may skip the issue.

## Wayfinding

When using the wayfinder skill, track the map in one `wayfinder:map` issue and its tickets as sub-issues labelled `wayfinder:<type>`. Select the first open, unassigned, unblocked ticket in map order. Record the outcome and link back to the ticket in the map's decisions.
