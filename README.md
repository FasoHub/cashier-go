# FasoHub Cashier for Laravel Go (`cashier-go`)

> Facturation, abonnements récurrents et gestion de paiements pour Laravel Go — port idiomatique de `laravel/cashier`.

[![Priorité](https://img.shields.io/badge/priorit%C3%A9-P0-blue)](https://github.com/FasoHub/ecosystem)
[![Licence: MIT](https://img.shields.io/badge/licence-MIT-green.svg)](LICENSE)

## À propos

`cashier-go` fait partie de l’écosystème [FasoHub](https://github.com/FasoHub/ecosystem). Il porte les fonctionnalités de `laravel/cashier` vers **Laravel Go**.

- Dépôt Rust frère : [`FasoHub/cashier-rs`](https://github.com/FasoHub/cashier-rs)
- Roadmap globale : [`FasoHub/ecosystem`](https://github.com/FasoHub/ecosystem)
- Suivi de parité : [`docs/parity.md`](docs/parity.md)

## Installation

```bash
go get github.com/fasohub/cashier-go
```

## Compatibilité

| `cashier-go` | Laravel Go | Référence Laravel PHP |
|---|---|---|
| `0.1.x` (en préparation) | `0.4.x` | `11.x`, `12.x` (`laravel/cashier`) |

## Développement local

```bash
gofmt -l .
go vet ./...
go test -race ./...
```

## Contribuer & Sécurité

Consulte [CONTRIBUTING.md](CONTRIBUTING.md) et [SECURITY.md](SECURITY.md).

## Licence

Distribué sous licence [MIT](LICENSE).
