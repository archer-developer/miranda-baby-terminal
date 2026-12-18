# План: Альбом малыша

PRD: `docs/prd/2026-12-19-photo-album.md`. Порядок: бэкенд снизу вверх, затем
UI, затем документация и деплой. Каждый шаг заканчивается `go test ./...`.

## API (spec §5.12)

| Маршрут | Назначение |
|---|---|
| `GET /api/photos?child=` | список `{photos:[{id,contentType,size,width,height,createdAt}]}`, новые сверху |
| `POST /api/photos?child=` | `multipart/form-data`, поле `photo`; 201 + запись; 413 `TOO_LARGE`, 415 `UNSUPPORTED_TYPE`, 422 `BAD_IMAGE` |
| `GET /api/photos/{id}/thumb?child=` | JPEG-миниатюра |
| `GET /api/photos/{id}/image?child=` | оригинал |

Все — за сессией; ребёнок должен быть среди видимых пользователю (тот же
access-probe, что у `/api/session`); чужой/несуществующий id → 404.

## Задачи

1. **`internal/album/blobs.go`** — интерфейс `Blobs{Put,Open,Delete}` и
   `FSBlobs` (каталог, ключи — только `[0-9a-f]{32}(.thumb)?.ext`, запись через
   временный файл + rename, права 0600/0700).
2. **`internal/album/process.go`** — декодирование JPEG/PNG (лимит пикселей),
   EXIF-ориентация (чтение APP1, 8 вариантов), центральный кроп в квадрат,
   box-даунскейл в 360 px, JPEG q82. Без новых зависимостей, без CGO.
3. **`internal/album/store.go`** — SQLite (modernc, как `push`): таблица
   `photos`, `Insert`, `List(child)`, `Get(id)`.
4. **`internal/album/service.go`** — `Add(child, user, bytes)`: определить тип
   по содержимому, миниатюра, `Put` оригинала и миниатюры, `Insert`; при
   ошибке — откат файлов. `List`, `Open(id, thumb)`.
5. **Конфиг** — `album.enabled` (по умолчанию true), `album.dir`
   (`data/photos`), `album.db_path` (`data/album.db`), `album.max_upload_mb`
   (25); `validate()`, `.dist`, тесты.
6. **`internal/httpserver/album.go`** — 4 маршрута, опция `WithAlbum`,
   проверка доступа к ребёнку, `Cache-Control`, `nosniff`, лимит тела.
7. **Wiring в `main.go`** — открыть store и `FSBlobs`, `WithAlbum`.
8. **UI** — вкладка в `index.html`, `screens/album.js` (сетка, загрузка,
   полноэкранный просмотр), `api.js` принимает `FormData`, ключи i18n
   en/be/ru, роут и `ENDPOINTS.album`, `make css`.
9. **Документация и nginx** — spec rev 6 (§5.12, S-89…S-96), оговорка в C3 в
   `CLAUDE.md`/README, `client_max_body_size` в `deploy/nginx/baby.conf.example`.
10. **Проверка:** `make check`, code-review, коммит, push, deploy (по
    подтверждению), дым-тест `/healthz`.

## Риски

- Тело 25 МБ в памяти: декодирование 12 МП ≈ 50 МБ — приемлемо для 2
  родителей; лимит пикселей (40 МП) защищает от «bomb».
- nginx по умолчанию режет тело >1 МБ (413) — править конфиг прокси на хосте.
- Старые телефоны могут отдавать HEIC — вернём 415 с понятным текстом.
