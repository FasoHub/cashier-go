# FasoHub Cashier for Laravel Go (`cashier-go`)

> Facturation récurrente, abonnements, factures et webhooks signés pour **Laravel Go** — port idiomatique, sans dépendance externe, de `laravel/cashier`.

[![Priorité](https://img.shields.io/badge/priorit%C3%A9-P0-blue)](https://github.com/FasoHub/ecosystem)
[![Licence: MIT](https://img.shields.io/badge/licence-MIT-green.svg)](LICENSE)

## Fonctionnalités

- **Cycle de vie complet des abonnements** : `Subscribe` (avec période d’essai, quantité, coupon), `Swap`, `Cancel` (fin de période / période de grâce ou immédiat), `Resume`, vérifications `Valid`, `Active`, `OnTrial`, `OnGracePeriod`, `Ended`, `Recurring`, `PastDue`, `HasPrice`.
- **Montants strictement entiers** (`int64` en plus petite unité monétaire : centimes, XOF — jamais de flottants).
- **Webhooks sécurisés** : vérification HMAC-SHA256 compatible `Stripe-Signature` (`t=...,v1=...`) en temps constant, fenêtre anti-replay configurable (5 min par défaut), limite body `1 MiB`, **idempotence atomique** (`cashier_webhook_events`) et synchronisation automatique de l’état local.
- **Extensibilité PSP** : interface `BillingProvider` (Stripe ou tout PSP local/international) + `MockProvider` déterministe pour les tests.
- **Persistance SQL paramétrée & migrations réversibles embarquées** : `SQLStore` (`database/sql` — PostgreSQL, MySQL, SQLite) et `MemoryStore` thread-safe.
- **Middlewares `net/http`** : `WebhookHandler()` et `RequireSubscribed(resolver, subType, priceID)`.

- Dépôt Rust frère : [`FasoHub/cashier-rs`](https://github.com/FasoHub/cashier-rs)
- Roadmap globale : [`FasoHub/ecosystem`](https://github.com/FasoHub/ecosystem)
- Suivi de parité : [`docs/parity.md`](docs/parity.md)

## Installation

```bash
go get github.com/fasohub/cashier-go
```

## Exemple rapide

```go
package main

import (
	"context"
	"net/http"
	"os"

	cashier "github.com/fasohub/cashier-go"
)

func main() {
	mgr, err := cashier.NewManager(
		cashier.NewMemoryStore(),
		cashier.NewMockProvider(nil),
		cashier.WithWebhookSecret(os.Getenv("STRIPE_WEBHOOK_SECRET")),
	)
	if err != nil {
		panic(err)
	}

	user := cashier.Billable{Type: "User", ID: "42", Email: "ada@fasohub.dev"}
	_, _ = mgr.Subscribe(context.Background(), user, "price_pro", cashier.WithTrialDays(14))

	mux := http.NewServeMux()
	mux.Handle("/webhooks/stripe", mgr.WebhookHandler())
}
```

## Développement local

```bash
gofmt -l .
go vet ./...
go test -race -cover ./...
go test -bench=. -benchmem -run=^$ ./...
```

## Licence

Distribué sous licence [MIT](LICENSE).
