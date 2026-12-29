# Документация baby-terminal

- `prd/index.md` — PRD продукта с журналом решений (D1–D4).
- `prd/2026-12-19-photo-album.md` + `plans/2026-12-19-photo-album.md` — альбом малыша (spec rev 6, §5.12).
- `prd/2026-12-29-walk.md` + `plans/2026-12-29-walk.md` — журнал прогулок (spec rev 7, §5.3).
- `specs/2026-12-09-baby-terminal-spec.md` — spec MVP (пункты приёмки S-*, текущая ревизия 7), контракт сервиса.

## Где теперь живут подготовительные планы и решения

Исполненные планы смежных сервисов перенесены к их коду (2026-12-12), решения извлечены в ADR:

| Что | План (архив) | ADR |
|---|---|---|
| Выпил auth из Миранды + Plan A (сервис miranda-auth) | `miranda-auth/docs/plans/archive/` | `miranda-auth/docs/adr/001–003` |
| Plan B (интерфейсы) + Plan C (remote-клиент, cutover) | `miranda/docs/plans/archive/` | `miranda/docs/adr/001` |
| Plan D (finish_feeding + allowlist) + серия патчей | `miranda-medical-card/docs/plans/archive/` | `miranda-medical-card/docs/adr/014` |

Все пути — относительно корня workspace (`localhost/miranda`). Pending-статусы сохранены в шапках архивов: sign-off на retention cleanup (Plan C, Task 18 Step 7) и регистрация токена терминала (Plan D, Task 8 Step 4 — отложено до деплоя терминала).

## Дизайн

Общая дизайн-система семейства — `design-system/` в workspace-репо (`miranda-workspace`): токены, компоненты, правила копирайта. Дизайн терминала строится на ней (PRD C4), более дружелюбный и шутливый.