# Changelog

Toutes les modifications notables de `cashier-go` sont documentées dans ce fichier.

Le format suit [Keep a Changelog](https://keepachangelog.com/fr/1.1.0/) et ce projet adhère au [Semantic Versioning](https://semver.org/lang/fr/).

## [0.1.0] - 2026-12-25

### Added
- Modèle complet `Billable`, `Subscription`, `SubscriptionItem`, `Money` (entiers `int64`), `Invoice`, `CheckoutSession`, `BillingPortalSession`.
- Cycle de vie complet des abonnements (`Subscribe`, `Swap`, `Cancel`, `Resume`, `Subscribed`) et états Laravel Cashier.
- Vérification HMAC-SHA256 `Stripe-Signature` en temps constant, fenêtre anti-replay, idempotence atomique (`cashier_webhook_events`) et synchronisation locale.
- `BillingProvider` + `MockProvider`, `MemoryStore`, `SQLStore` paramétré et migrations réversibles embarquées (PostgreSQL, MySQL, SQLite).
- Handlers et middlewares `net/http` (`WebhookHandler`, `RequireSubscribed`) avec tests `-race` et benchmarks.
