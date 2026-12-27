# Serve the interactive web app and API from one application

Moneyrows needs fast mobile entry and interactive reporting, with one maintainer and one initial user. Use a feature-oriented modular monolith in one repository: a Go backend serving an embedded React and TypeScript single-page application built with Vite. Package both in one OCI image so the browser and API share an origin and production needs no separate frontend runtime.

## Considered options

Server-rendered forms simplify initial delivery, but filtering, suggestions and chart navigation benefit from client-side state. Independent deployments add coordination without a current scaling need. A full TypeScript stack would simplify type sharing; Go's self-contained executable and small runtime footprint were preferred. Rust's additional complexity offered little benefit at this workload.

## Consequences

Keep validation, financial rules and report aggregation authoritative on the backend, independent of charts and entry point. The [shared API contract](0003-shared-api-and-access.md) addresses type drift between languages. Separate deployments remain possible if requirements change.
