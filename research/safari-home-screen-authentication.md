# Safari Home Screen authentication

Research for [Safari home-screen authentication behaviour](https://github.com/nreymundo/moneyrows/issues/6), checked 27 December 2026. Scope: current iPhone and iPad Safari/Home Screen web apps, OIDC redirects, and the dedicated transaction-entry route.

## Findings

### Documented platform behavior

- The [Web Application Manifest specification](https://www.w3.org/TR/appmanifest/#start_url-member) defines `start_url` as the preferred launch URL. A manifest pointing to the dashboard can therefore defeat the intent of installing from entry. Check the entry page’s manifest and verify the actual launch destination on both devices.

- **A Home Screen icon is not always an app window.** On iOS/iPadOS 26, adding a site to the Home Screen opens it as a web app by default; the user can turn off “Open as Web App” and create a browser bookmark instead. Safari 26 says there are no installability requirements. On earlier versions, app-like standalone behavior depends on web app metadata/manifest configuration. [WebKit, Safari 26](https://webkit.org/blog/17333/webkit-features-in-safari-26-0/#every-site-can-be-a-web-app-on-ios-and-ipados); [Apple archived configuration guide](https://developer.apple.com/library/archive/documentation/AppleApplications/Reference/SafariWebContent/ConfiguringWebApplications/ConfiguringWebApplications.html).
- **At installation, cookies can be copied; other state is not.** Since iOS/iPadOS 17.2, adding a web app copies the source browser’s cookies, including cookie-backed login state. WebKit explicitly says other website data is not shared/copied. Thus Local Storage or IndexedDB login state should not be assumed to transfer. This is a one-time copy, not ongoing cookie synchronization. [WebKit, Safari 17.2](https://webkit.org/blog/14787/webkit-features-in-safari-17-2/#login-cookies); [Apple Safari 17.2 release notes](https://developer.apple.com/documentation/safari-release-notes/safari-17_2-release-notes).
- **The installed app and Safari have separate website data.** WebKit documents Home Screen web-app data as isolated from Safari. A sign-in performed later in Safari therefore must not be expected to sign in the installed app, nor vice versa. [WebKit, ITP / Home Screen web application domain](https://webkit.org/blog/11338/cname-cloaking-and-bounce-tracking-defense/#home-screen-web-application-domain-exempt-from-itp).
- **OIDC specifies the protocol redirect, not the platform window.** In Authorization Code Flow, the provider redirects the user agent to the client’s registered `redirect_uri` with a code and returned `state`; the client validates the response and exchanges the code. OIDC does not promise that an iOS Home Screen web app remains the presenting window throughout a cross-origin trip to an identity provider, or that a callback is restored to the precise route from which login began. [OpenID Connect Core 1.0, §§3.1.1–3.1.3](https://openid.net/specs/openid-connect-core-1_0.html#CodeFlowAuth).

### Practical conclusions (inferences, not Apple guarantees)

- If the app session uses an HTTP cookie, it is the kind of authentication state Safari can copy when the user installs the app while signed in. Existing installations are not documented to receive a later cookie refresh from Safari.
- For this application, the copied cookie can later expire or be revoked according to server policy. On a fresh launch with a valid app-store cookie, the app should be able to resume the session; with an expired session, it must authenticate again. Cookie continuity cannot override server-side expiry. Moneyrows currently specifies seven days inactive / 30 days absolute session expiry and secure, HTTP-only cookies with CSRF protection ([product decisions](../docs/product.md#access-and-privacy), [ADR 0003](../docs/adr/0003-shared-api-and-access.md)).
- Model OIDC as a top-level navigation to the provider and back to a callback on the Moneyrows origin. Persist a short-lived, validated return target (e.g. the entry route) across the round trip, bind it to unpredictable `state`, and redirect to that target only after successful callback/session establishment. This app-level continuation is what can preserve “return to entry”; do not rely on the browser preserving SPA memory or the exact launch page.
- Keeping the callback on the app origin avoids depending on cross-site cookie access for the app session. Provider cookies belong to the provider and their availability is subject to that provider’s own browser context and policy; the app’s session cookie should be set by the app’s same-origin callback response.
- Avoid putting a transaction, amount, counterparty, credential, or bearer token in the return URL. Use a fixed/allow-listed internal path and validate it to prevent open redirects and data leakage. Do not treat `state` as an authentication credential.

## What remains device-dependent

Apple/WebKit documentation establishes cookie-copy and data-isolation behavior but does not guarantee, for every OS patch, provider, or account state:

- whether a particular OIDC provider’s full login/MFA flow leaves the Home Screen web app in place, opens Safari, or presents another system/browser UI;
- whether the callback visibly returns to the original app window after provider redirects, especially with intermediate domains, external links, cancellation, or process suspension;
- the exact first screen after a cold launch, app termination, device restart, or expired/revoked cookie;
- how provider SSO cookies or third-party-cookie restrictions affect reauthentication; or
- whether user-selected “Open as Web App” settings and icon/launch metadata match the intended entry experience on each supported OS.

These are not reasons to assume failure; they are gaps in published guarantees and need real-device confirmation. Simulator evidence is useful but does not replace iPhone/iPad checks.

## Smallest useful real-device checks

Use synthetic accounts and records only. Do not use a personal login, financial data, or capture credentials/cookies in logs, screenshots, or recordings.

1. **Entry and installation:** On a current iPhone and iPad, add the app from Safari with “Open as Web App” enabled. Confirm the icon/name and that launch opens the intended entry route. Repeat with the option disabled to distinguish a browser bookmark from an app window.
2. **Cookie copy and isolation:** Sign in in Safari, install the app, and verify the installed app starts authenticated. Change a harmless test cookie in Safari and check that the installed app retains its original value. Test logout separately: copied cookies may identify the same server session, so revoking that session can sign out both contexts. Record OS version and installation browser.
3. **OIDC round trip:** From a cold-launched installed app, begin login, complete a synthetic provider login, and confirm return to entry—not dashboard—with no secret or sensitive data in the URL. Repeat cancellation and a failed callback safely. Observe whether provider screens remain in or leave the web app.
4. **Session boundaries:** In the installed app, test a valid session across force-quit/relaunch; then test a deliberately expired/revoked session and confirm reauthentication returns to entry. Test inactivity and absolute expiry separately if practical, without waiting 7/30 days (use a controlled test configuration or server-side revocation for the first pass).
5. **Entry safety:** Confirm a failed/expired authentication never submits an entry, and that after returning the entry form is usable, defaults are correct, and no balances or unrelated dashboard content is exposed.

For session design, checks 2–4 are the minimum to validate browser-context assumptions. For the entry prototype, checks 1, 3, and 5 are the minimum; check 4 verifies the recovery path.

## Source notes

- WebKit’s Safari 17.2 article is the clearest first-party statement of copy-at-install semantics and the “cookies only” limitation. Safari 26 updates the Home Screen launch default and makes the user’s “Open as Web App” choice explicit; it does not announce a change to cookie isolation.
- The archived Apple standalone-mode guide predates modern Home Screen web apps and is cited only for the historical/metadata distinction, not as the current complete platform contract.
- ADR 0003 supplies the existing session-cookie design and leaves Home Screen navigation open.
