# Changelog

## 0.1.0 (2027-01-02)


### Features

* **api:** accept idempotent automation submissions and check v1 compatibility ([#108](https://github.com/nreymundo/moneyrows/issues/108)) ([a247534](https://github.com/nreymundo/moneyrows/commit/a2475340f53317d2796d57f6d637a90a11d796fa))
* **auth:** issue and revoke integration tokens for category discovery ([#106](https://github.com/nreymundo/moneyrows/issues/106)) ([aba361e](https://github.com/nreymundo/moneyrows/commit/aba361edf3d1dae4d260f77dcf8f21fa2ce6ba94))
* **auth:** sign in securely and return to the requested Moneyrows screen ([#71](https://github.com/nreymundo/moneyrows/issues/71)) ([2cad39c](https://github.com/nreymundo/moneyrows/commit/2cad39cd2908d7abda4d4a8c906127407d198c69))
* **dashboard:** show exact month-to-date and year-to-date summaries ([#87](https://github.com/nreymundo/moneyrows/issues/87)) ([46cbff8](https://github.com/nreymundo/moneyrows/commit/46cbff889ceaf234b356e8076b842864d3090c46))
* **dashboard:** show monthly income, net expenses and cumulative savings ([#105](https://github.com/nreymundo/moneyrows/issues/105)) ([d75867d](https://github.com/nreymundo/moneyrows/commit/d75867d89e453ea4a3e7e896dea989c441e3a611))
* **database:** create and validate coordinated SQLite snapshots ([#112](https://github.com/nreymundo/moneyrows/issues/112)) ([83fca3c](https://github.com/nreymundo/moneyrows/commit/83fca3c87c6c32fba7a37bbb84963e5825c10d79))
* **database:** initialize and validate durable SQLite storage before serving ([#68](https://github.com/nreymundo/moneyrows/issues/68)) ([51add01](https://github.com/nreymundo/moneyrows/commit/51add011422b5c1a5c046d10e48457b9ba707ed4))
* **database:** restore verified snapshots with credentials revoked ([#116](https://github.com/nreymundo/moneyrows/issues/116)) ([7313257](https://github.com/nreymundo/moneyrows/commit/7313257bb04d083c1309d4f0e0c2d709ebe278b9))
* **entry:** correct the original transaction from its save confirmation ([#98](https://github.com/nreymundo/moneyrows/issues/98)) ([dd08082](https://github.com/nreymundo/moneyrows/commit/dd080827ec527c59726c4ce89a71b3f04103c081))
* **entry:** create categories and select compatible active categories ([#80](https://github.com/nreymundo/moneyrows/issues/80)) ([9d65287](https://github.com/nreymundo/moneyrows/commit/9d6528715d553a6db9a4eddd7156f72fc720a2a6))
* **entry:** find recent counterparties and categories on mobile ([#83](https://github.com/nreymundo/moneyrows/issues/83)) ([bf243b1](https://github.com/nreymundo/moneyrows/commit/bf243b172f9f86a8e29ef7670f3efdf7b4e92b15))
* **entry:** record and confirm durable expenses ([#81](https://github.com/nreymundo/moneyrows/issues/81)) ([3f6f707](https://github.com/nreymundo/moneyrows/commit/3f6f7071a90fbf914ec0b0d7480004493b8c793a))
* **entry:** record income, refunds and investment movements ([#82](https://github.com/nreymundo/moneyrows/issues/82)) ([fdb7e6b](https://github.com/nreymundo/moneyrows/commit/fdb7e6bc8f3c6d332642139e0878e4100db82756))
* **entry:** recover interrupted saves and guard unsaved drafts ([#84](https://github.com/nreymundo/moneyrows/issues/84)) ([c6db057](https://github.com/nreymundo/moneyrows/commit/c6db057df68a62ab1fcfb83bd6b10639c9bb98be))
* **import:** commit reviewed historical transactions atomically ([#114](https://github.com/nreymundo/moneyrows/issues/114)) ([415b7e8](https://github.com/nreymundo/moneyrows/commit/415b7e8b77b2c345360cb55154362f6ac9d81aeb))
* **importer:** review historical CSV records and reuse verified decisions ([#111](https://github.com/nreymundo/moneyrows/issues/111)) ([74786d5](https://github.com/nreymundo/moneyrows/commit/74786d5c7ca3f791a34d8d812baadce658fa7c40))
* **import:** reconcile historical records and financial totals to the cent ([#117](https://github.com/nreymundo/moneyrows/issues/117)) ([7cb74ae](https://github.com/nreymundo/moneyrows/commit/7cb74ae1db66f1fcd09c47df7189c7367d1cbf6c))
* **ops:** expose private diagnostics and protect shutdown rollback ([#76](https://github.com/nreymundo/moneyrows/issues/76)) ([edd14af](https://github.com/nreymundo/moneyrows/commit/edd14af0c9fbe670f07653ebc28a908cd0299fde))
* **references:** manage categories and counterparties with reviewed revisions ([#86](https://github.com/nreymundo/moneyrows/issues/86)) ([98358d4](https://github.com/nreymundo/moneyrows/commit/98358d49dbebc62489ffca3c5f868114efcd8755))
* **reports:** compare income and expense categories by period ([#110](https://github.com/nreymundo/moneyrows/issues/110)) ([5e37604](https://github.com/nreymundo/moneyrows/commit/5e37604d19d907967108eeeae181b9912f0b582a))
* **reports:** explore financial totals and monthly averages by period ([#107](https://github.com/nreymundo/moneyrows/issues/107)) ([7609e9b](https://github.com/nreymundo/moneyrows/commit/7609e9b4e939e31716dc9213ee83ed6ae16e99cf))
* **reports:** inspect monthly income and expense category activity ([#109](https://github.com/nreymundo/moneyrows/issues/109)) ([1bb5d45](https://github.com/nreymundo/moneyrows/commit/1bb5d453a86c2f7c90926bfda085b714d8a5e7d3))
* run Moneyrows locally and as a self-contained production image ([#65](https://github.com/nreymundo/moneyrows/issues/65)) ([bfada4c](https://github.com/nreymundo/moneyrows/commit/bfada4cc8aa96dc18f784b2fc19b4be04318e335))
* **transactions:** browse and filter active transaction history ([#85](https://github.com/nreymundo/moneyrows/issues/85)) ([30f3def](https://github.com/nreymundo/moneyrows/commit/30f3defb42813983df47633515846020c10fc6fd))
* **transactions:** confirm permanent removal and atomically empty trash ([#97](https://github.com/nreymundo/moneyrows/issues/97)) ([f550278](https://github.com/nreymundo/moneyrows/commit/f550278ceaf881deb55853d1f7d695dfbfbff1bf))
* **transactions:** correct active transactions without overwriting newer changes ([#90](https://github.com/nreymundo/moneyrows/issues/90)) ([781f278](https://github.com/nreymundo/moneyrows/commit/781f278fab15185eb27b2a3aff2d24c058abc7a5))
* **transactions:** move transactions to trash and restore them safely ([#89](https://github.com/nreymundo/moneyrows/issues/89)) ([dfed6c9](https://github.com/nreymundo/moneyrows/commit/dfed6c96f5786d9cac2a8ea096ff10349a4371e0))
* **web:** adopt the approved dashboard design across Moneyrows ([#121](https://github.com/nreymundo/moneyrows/issues/121)) ([c0ea01f](https://github.com/nreymundo/moneyrows/commit/c0ea01f3eb0be925d4771d888365d3394afda5ce))


### Bug Fixes

* **ci:** recover the first release and skip tests on release metadata ([#124](https://github.com/nreymundo/moneyrows/issues/124)) ([26b47d0](https://github.com/nreymundo/moneyrows/commit/26b47d0acd0f46e3dd1cd2a7256a947334b777b0))
* **database:** reject incompatible schemas before upgrade and verify record preservation ([#115](https://github.com/nreymundo/moneyrows/issues/115)) ([9c48e63](https://github.com/nreymundo/moneyrows/commit/9c48e63535d0b134b398efe06898d6ccda6f6446))
