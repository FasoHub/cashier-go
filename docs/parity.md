# Parité fonctionnelle — Cashier (Go)

Référence Laravel PHP : `laravel/cashier`

| Fonctionnalité | Statut | Notes d’implémentation |
|---|---|---|
| Gestion des clients (`Billable` + `BillingProvider.CreateCustomer`) | Implémenté | Identifiant externe provider résolu automatiquement si absent |
| Abonnements (`Subscribe`, `Swap`, `Cancel`, `Resume`, grace period) | Implémenté | Parité états : `Valid`, `Active`, `OnTrial`, `OnGracePeriod`, `Ended`, `Recurring`, `PastDue` |
| Paiements ponctuels et Checkout Sessions | Implémenté | `Manager.Checkout` + `CheckoutSession` (modes `subscription` & `payment`) |
| Vérification stricte des signatures de webhooks | Implémenté | HMAC-SHA256 temps constant, anti-replay 5 min, limite body 1 MiB, idempotence atomique |
| Factures, reçus et portail client | Implémenté | `Manager.Invoices` (montants entiers `int64`) & `Manager.BillingPortal` |
| Coupons, promotions et périodes d’essai | Implémenté | `WithCoupon`, `WithTrialDays`, `WithQuantity` |
| Persistance SQL paramétrée & migrations réversibles | Implémenté | `SQLStore` (`database/sql` — Postgres, MySQL, SQLite) + migrations `up`/`down` embarquées |

> Ce tableau est mis à jour à chaque pull request ajoutant ou modifiant une fonctionnalité.
