# GOsapiens

## Команда

- Полина (`@polisha067`)
- Даша (`@klarty-n`)
- Марго (`@kmradished`)
- Арина (`@arina280607-cell`)

## ЛР5–6 запуск и жизненный цикл

Исходный commit работы Марго — `6dcef6a2461a4678e2b0861238dbd4c1c62fd407`,
с ranking Полины. Существующие таблицы, бизнес-маршруты и DTO сохраняются.

### Новый учебный стенд

Нужны Docker Compose v2; для проверочного сценария — Bash, curl и Python 3.
Вне контейнеров используется Go 1.24.0 или новее.

```bash
cp .env.example .env
docker compose up -d --wait db
bash scripts/db.sh migrate
bash scripts/db.sh reset
docker compose up -d --build --wait --wait-timeout 40
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/readyz
```

Reset очищает бизнес-данные только БД выбранного Compose-проекта и загружает
учебные фикстуры. Его выполняют при подготовке тестовых данных. Повторный запуск,
восстановление зависимостей и пересоздание backend выполняются без reset.
Имена сервисов используются во внутренней сети, порты опубликованы только на
127.0.0.1. БД сохраняется в именованном volume. У backend exec-entrypoint и
10 секунд на остановку контейнера: graceful shutdown, принудительная отмена и cleanup.

### Настройки и допуск запросов

Пример переменных — `.env.example`. Вне Compose задаются также DATABASE_URL,
PROFILE_URL и RANKING_ADDR. Отсутствующий DATABASE_URL или неверные пределы
останавливают setup с понятной ошибкой. Пароли и DSN в логи не выводятся.

| Переменная | По умолчанию | Назначение |
| --- | --- | --- |
| MAX_ACTIVE_REQUESTS | 4 | N активных бизнес-запросов на экземпляр |
| MAX_QUEUED_REQUESTS | 8 | Q ожидающих; допускается 0 |
| DB_MAX_CONNS | 8 | Отдельный предел пула PostgreSQL |
| STARTUP_TIMEOUT | 3s | Начальное подключение к БД |
| COMMAND_TIMEOUT | 700ms | Общий бюджет запроса, включая очередь |
| RANKING_ADDR | 127.0.0.1:9091 | В Compose ranking:9091 |
| RANKING_TIMEOUT | 200ms | RPC в пределах общего бюджета |
| PROBE_INTERVAL | 1s | Период наблюдения зависимостей |
| PROBE_TIMEOUT | 300ms | Бюджет одного наблюдения |
| READY_TTL | 3s | Срок снимка; больше PROBE_INTERVAL |
| RECOVERY_THRESHOLD | 2 | Успешные наблюдения БД для восстановления |
| SHUTDOWN_TIMEOUT | 3s | Отдельный срок graceful shutdown |

При W workers в одном запросе два активных запроса допускают до 2W задач,
экземпляр — до NW. При двух репликах лимиты раздельные: 2N активных и 2Q
ожидающих, до 2NW задач и 16 соединений БД при текущем DB_MAX_CONNS.
Предел workers задаёт реализация рекомендаций Даши. Пул не заменяет лимит
запросов или workers; monitor тоже использует его и имеет свой deadline.

`/healthz` — liveness, всегда 200, пока процесс обслуживает HTTP.
`/readyz` читает только снимок monitor, не обращаясь к зависимостям.
Поля ответа: ready, database, ranking, draining, active, queued.
Начальное состояние — не готов. Одного Ping недостаточно: проверяется рабочая
схема. Ошибка БД сразу сбрасывает успешные наблюдения, восстановление требует
двух успехов. Устаревший снимок не допускает работу. Сбой ranking отражается
в снимке, но не закрывает приём; восстановление подтверждается успешным RPC.

| Ситуация | HTTP и code |
| --- | --- |
| Снимок ещё не готов, устарел или начат drain | 503 not_ready |
| Заполнены активные места и очередь | 503 overloaded |
| Ожидающий запрос прекращён при drain | 503 draining |
| Бюджет истёк в очереди | 504 request_timeout |
| Ошибка соединения с БД до следующего probe | 503 database_unavailable |

Прежние предметные ошибки и commit_unconfirmed сохраняются. Внутренняя ошибка
БД логируется обработчиком с request ID; HTTP не раскрывает её. Отмена
ожидающего запроса освобождает место. После получения разрешения контекст
проверяется повторно. Health/readiness не занимают бизнес-места.

### Миграции и остановка

Migrate хранит применённые номера в schema_migrations, повтор безопасен.
SQL из sql/NNN.sql и его номер выполняются одной транзакцией. Существующая
схема 001 из ЛР4 принимается после проверки без сброса записей. Новые изменения
схемы добавляются следующим номером; библиотека миграций не используется.

При сигнале backend закрывает допуск и отменяет ожидающие запросы. Активным
обработчикам даётся срок SHUTDOWN_TIMEOUT. Затем отменяется их контекст и
закрываются HTTP-соединения. Main дожидается обработчиков, очереди и monitor,
потом закрывает listener, gRPC-клиент, пул и HTTP transport в обратном порядке.
Успешный probe после drain не открывает приём. В логах есть drain started и
request handlers and monitor stopped; при превышении срока — grace period expired.
После закрытия соединения допустима ошибка соединения вместо HTTP-ответа.

Ошибка setup также запускает обратный cleanup. Исходная причина и ошибки Close
сохраняются через errors.Join/errors.Is. Если родительский контекст отменён
к концу setup, стек ресурсов не передаётся наружу.

### Проверки

```bash
go build ./...
go test -count=1 ./...
go vet ./...
go test -race -count=1 ./...
TEST_DATABASE_URL="$DATABASE_URL" go test -race -tags=dbintegration -count=1 ./internal/postgres ./cmd/server -v
bash scripts/lr56-smoke.sh
```

Smoke создаёт отдельный Compose-проект с новыми volumes и случайными портами.
На выходе удаляет только собственный стенд. Проверяет пустую БД без схемы,
миграции и фикстуры, создание результата через API, принятие схемы ЛР4 без
журнала миграций, повтор migrate, отказ/возврат ranking и БД, request ID в логе,
пересоздание backend без seed и повтор команды. Расхождение завершает сценарий
с ошибкой. Ожидание состояния ограничено 40 секундами. В CI это Compose lifecycle.

| Проверка | Подтверждение |
| --- | --- |
| TestAdmissionQueueCancellationAndReuse | N=1/Q=1: отказ третьему, отмена очереди, следующий приём |
| TestAdmissionChecksCancellationAfterPermit | Отмена после получения разрешения и Q=0 |
| TestReadinessRecoveryExpiryAndDrain | Начало, отказ, восстановление, устаревание, необратимый drain |
| TestManagedShutdownWaitsForRPCHandlersAndMonitor | Настоящий RPC, очередь, оба пути остановки и порядок закрытия |
| TestCleanupContinuesInReverseOrderAndKeepsErrors | Продолжение после двух ошибок Close, обратный порядок и причины |
| TestSetupListenerFailureClosesDatabasePool | Частичная ошибка с настоящей БД не оставляет пул |
| TestReadinessRequiresSchemaAndRecoversAfterMigration | Удачный Ping без схемы не означает готовность |

При первом просмотре обнаружен незавершённый принудительный путь остановки:
прежний Run закрывал соединения, но не ждал обработчиков перед закрытием пула.
Владелец — Марго; исправление — RunManaged; повторная проверка —
TestManagedShutdownWaitsForRPCHandlersAndMonitor.

Клиент Арины и рекомендации Даши отсутствуют в исходном develop этого изменения.
Сейчас RPC используется monitor. При интеграции клиента и рекомендаций нужно
использовать одно соединение для probe и рабочего RPC. Этот smoke не заменяет
полный accept-mvp: HTTP fallback, partial, новый порядок и замеры добавляются
при общей интеграции. Задачи: Марго #44, Полина #41 (PR #45), Даша #42, Арина #43.
Ссылки на PR Марго, review, сдаваемый commit и итоговый CI дополняются после
публикации изменений и общего прогона командой.

Фактические проверки восстановленных изменений 08.12.2026: Linux amd64,
Go 1.26.11. Build, vet и go test -race -count=1 ./... прошли. Также проверены
gofmt, bash -n, синтаксис YAML и компиляция тестов с dbintegration без запуска.
Зависимости использовались в версиях go.mod через временный modfile с локальными
копиями: доступ к proxy ограничен; go.mod/go.sum проекта не менялись.
PostgreSQL и Docker в этой среде отсутствуют: реальный dbintegration и Compose
smoke остаются обязательными прогонами на учебном стенде или в CI.

## PostgreSQL для ЛР4

Общие договорённости команды: [контракт ЛР4](lr4-contract.md).
Исходная сборка ЛР3 — commit `efe8ce6921ef0fd721497a1af3c922e1c0359d56`.
Сервер `cmd/server` использует PostgreSQL для лайков, мэтчей, блокировок, профилей
и выдачи кандидатов. Profile API проверяет наличие и активность профилей перед
записью лайка.

Для ЛР4 нужны Go 1.24.0 или новее и Docker Compose. Версия Go и pgx совпадают
с примером Lab04 преподавателя. ORM и библиотека миграций не используются.

Запуск отдельной локальной учебной БД:

```bash
docker compose up -d --wait db
bash scripts/db.sh migrate
bash scripts/db.sh reset
export DATABASE_URL='postgres://gosapiens:gosapiens@127.0.0.1:55432/gosapiens?sslmode=disable'
```

`migrate` применяет номерные SQL и записывает их в schema_migrations;
повтор пропускает применённые номера. Схема 001 из ЛР4 принимается без потери
данных. Следующие изменения добавляются новой номерной миграцией.
`reset` удаляет бизнес-данные локальной учебной
БД и загружает фикстуры. Эти скрипты используют только БД из compose.yaml.
Для собственной PostgreSQL примените те же SQL через psql и задайте свой URL.
Пароли в Compose предназначены для локального учебного запуска.

Фикстуры сохраняют порядок кандидатов ЛР3. Для u1 нет исходящих Like, u7
заблокировал u1. Дополнительно u2 лайкнул u5, а у u4/u6 уже есть активный мэтч.
Пары без реакций можно проверять на u1/u2. Данные сохраняются в Docker volume
между остановками; `docker compose stop db` останавливает БД.

Проверки на настоящей PostgreSQL:

```bash
TEST_DATABASE_URL="$DATABASE_URL" go test -race -tags=dbintegration -count=1 ./internal/postgres -v
```

Тесты создают и удаляют только собственные schemas; нужны права CREATE SCHEMA.
При отсутствии TEST_DATABASE_URL обязательная команда падает, а не делает Skip.
Проверяются миграция/фикстуры, UNIQUE/FK/CHECK, захват существующей и ещё не
созданной пары, отмена ожидания и откат промежуточной записи. Тесты конкурентных
`Like`/`Block` и `Like`/`Unlike` проверяют оба порядка команд и подтверждают
ожидание блокировки через `pg_blocking_pids`.
CI запускает эту команду с сервисом PostgreSQL.

### Профиль с проверкой версии

Задача Полины [#33](https://github.com/kmradished/GOsapiens/issues/33).
Маршруты GET и PUT `/v1/profiles/{profileID}` регистрирует `profilehttp.NewHandler`.
Общая сборка использует действующий middleware `X-Demo-User`.

```bash
go test ./internal/profilehttp
TEST_DATABASE_URL="$DATABASE_URL" go test -race -tags=dbintegration -count=1 ./internal/postgres -run 'Profile'
```

## HTTP-приложение — ЛР4

Нужен Go 1.24.0 или новее. Команды выполняются из корня репозитория.
Приложение и Profile API запускаются в двух терминалах; публичные API не используются.

Первый терминал — локальная зависимость:

```bash
go run ./cmd/profile-api
```

Во втором терминале задай `DATABASE_URL`, как указано выше, и запусти приложение:

```bash
go run ./cmd/server
```

Приложение слушает `127.0.0.1:8080`, Profile API — `127.0.0.1:8081`.
Проверка запуска: `curl -i http://127.0.0.1:8080/healthz`.
Перед бизнес-сценарием дождитесь 200 от `http://127.0.0.1:8080/readyz`.
Настройки адресов, бюджетов и лимитов описаны в [API-контракте](api-contract.md#конфигурация-и-ресурсы).
Пример с другими адресами:

```bash
go run ./cmd/profile-api -addr 127.0.0.1:9091
# В другом терминале:
HTTP_ADDR=127.0.0.1:9090 PROFILE_URL=http://127.0.0.1:9091 go run ./cmd/server
```

Фикстуры PostgreSQL находятся в `sql/reset.sql`, фикстуры Profile API — в `internal/demodata`:

| ID | Состояние |
| --- | --- |
| `u1` | Текущий пользователь в примерах |
| `u6`, `u2`, `u5`, `u4` | Активные кандидаты для `u1` в таком порядке |
| `u3` | Неактивный профиль |
| `u7` | Активный профиль, заблокировавший `u1` |

У всех профилей есть фильм `Dune`. Поэтому для `u1` с `interest=Dune&limit=2`
первая страница содержит `u6`, `u2`, вторая — `u5`, `u4`.
У `u1` на старте нет исходящих лайков, просмотров и дизлайков.

| Маршрут | Use case и прежняя логика | Автор |
| --- | --- | --- |
| `PUT /v1/me/likes/{targetID}` | `LikeContext`: допуск из ЛР1, чистый `DecideLike` из ЛР2, транзакция PostgreSQL | Арина; проверка допуска и HTTP-профили — Полина |
| `GET /v1/me/pairs/{targetID}` | `PairMatched`: чтение сохранённой пары без записи | Арина |
| `GET /v1/me/discovery` | `DiscoveryService.Discover`: правила `available`/`interests` из ЛР1, фильтр, страницы и актуальные Like | Даша |
| `DELETE /v1/me/likes/{targetID}` | Отзыв собственного лайка и деактивация мэтча | Марго |
| `PUT /v1/me/blocks/{targetID}` | Блокировка и деактивация мэтча | Даша |
| `GET /v1/profiles/{profileID}`, `PUT /v1/profiles/{profileID}` | Чтение и изменение своего профиля с проверкой версии | Полина |
| Общая сборка | Один store для всех маршрутов, конфигурация, middleware, HTTP-сервер и его остановка | Марго |

Сценарий проверяет выдачу, лайк и повтор, мэтч, отзыв, блокировку, редактирование
профиля, отказ при старой версии и ошибки Profile API. Запусти его в третьем
терминале после загрузки фикстур:

```bash
bash scripts/lr4-demo.sh
```

Перед повтором восстанови учебные данные командой `bash scripts/db.sh reset`.
Для других адресов задай переменные `APP_URL` и `PROFILE_URL` перед запуском скрипта.

Чтобы проверить сохранность, после успешного сценария перезапусти только
`cmd/server` с тем же `DATABASE_URL`, затем выполни:

```bash
bash scripts/lr4-demo.sh after-restart
```

Скрипт проверит, что изменение профиля и блокировка сохранились. Так же можно
проверить второй экземпляр сервера с той же БД. Запусти его с
`HTTP_ADDR=127.0.0.1:8082 go run ./cmd/server` и передай его адрес скрипту:

```bash
APP_URL=http://127.0.0.1:8082 bash scripts/lr4-demo.sh after-restart
```

`X-Demo-User` — учебная идентичность, которую клиент может подставить самостоятельно.
Отсутствующий или неверный заголовок даёт `400`; предметные проверки остаются в приложении.
Каждый ответ получает серверный `X-Request-ID`; журналы содержат этот ID, метод,
путь, статус, длительность, а при ошибке — внутреннюю причину с тем же ID.

Для остановки приложения нажми `Ctrl+C` в его терминале. Оно ждёт активные запросы
до `SHUTDOWN_TIMEOUT`, затем принудительно закрывает соединения и сообщает об ошибке,
если времени не хватило. Команда `go build -o /tmp/gosapiens-server ./cmd/server`
создаёт отдельный бинарник для проверки `SIGTERM`: запускай его вместо `go run`.

## gRPC-сервис ranking — ЛР5–6

Сервис `ranking.v1.RankingService` принимает до 100 кандидатов за один вызов
`Rank`. Идентификаторы должны быть уникальными и содержать хотя бы один
непробельный символ. Три счётчика общих интересов должны быть неотрицательными.
Пропущенный счётчик равен нулю, пустой пакет даёт пустой результат. Ошибки
входных данных возвращаются со статусом `InvalidArgument`.

Фильмы, музыка и книги имеют одинаковый вес. Каждый общий интерес добавляет один
балл. Сервис возвращает все переданные ID ровно по одному, от большего балла к
меньшему. При равном балле ID идут в лексикографическом порядке.

Запустите сервис из корня проекта.

```bash
go run ./cmd/ranking -addr 127.0.0.1:9091
```

В другом терминале можно проверить порядок через `grpcurl`.

```bash
grpcurl -plaintext -import-path . -proto api/ranking/v1/ranking.proto \
  -d '{"candidates":[{"candidateId":"u2","commonMusicCount":1},{"candidateId":"u1","commonMoviesCount":1,"commonBooksCount":1}]}' \
  127.0.0.1:9091 ranking.v1.RankingService/Rank
```

Результат — `["u1", "u2"]` с баллами 2 и 1. Если повысить
`commonMusicCount` у `u2` до 3, результат будет `["u2", "u1"]`.

```bash
go test -count=1 ./internal/ranking -v
go test -race -count=1 ./...
```

В `internal/rankingtest` сервер `UnavailableServer` возвращает
`Unavailable`. `NewBlockingServer` позволяет дождаться `Started()`
перед остановкой backend, продолжить RPC через `Release()` или дождаться
подтверждения отмены через `Canceled()`.

Чтобы обновить Go-код после изменения схемы, установите `protoc` и добавьте
генераторы `protoc-gen-go` v1.36.5 и `protoc-gen-go-grpc` v1.5.1 в `PATH`.

```bash
protoc --go_out=. --go_opt=paths=source_relative \
  --go-grpc_out=. --go-grpc_opt=paths=source_relative api/ranking/v1/ranking.proto
```

## Структура проекта

- `internal/domain` — общие типы предметной области
- `internal/discovery/interests` — подбор по общим интересам
- `internal/discovery/available` — подбор кандидатов с ограничениями
- `internal/likes` — проверка допустимости лайка
- `internal/matching` — создание мэтча
- `internal/application` — общий сервис обработки лайка
- `internal/memory` — хранилища профилей, взаимодействий и состояния пар в памяти
- `internal/jsonpairs` — хранение состояния пар в JSON-байтах
- `internal/storecontract` — общие контрактные тесты хранилищ пар
- `internal/integration` — сквозной тест обработки лайков
- `internal/demodata` — общие фикстуры приложения и Profile API
- `internal/webserver` — настройки, middleware и остановка HTTP-сервера
- `internal/postgres` — операции хранилища ЛР4
- `cmd/server` — сборка и запуск HTTP-приложения
- `cmd/profile-api` — отдельная локальная HTTP-зависимость
- `cmd/demo` — демонстрационный запуск контрактов A и C
- `cmd/available-demo` — демонстрационный запуск контракта B
- `cmd/matching-demo` — демонстрационный запуск контракта D

## Проверка лайка

Проверяет возможность поставить лайк кандидату.
Возвращает разрешение или причину отказа: лайк себе, отсутствующий
или неактивный профиль, блокировка.
Ошибка хранилища возвращается отдельно.

Повторный Like допускается; отсутствие изменений и пропуск `Save`
определяет application-слой.

Реализация: `internal/likes`, хранилище: `internal/memory/like_state.go`.

## Создание мэтча — контракт D

Исполнитель: @arina280607-cell. Задача: #4.

Service.Resolve принимает два непустых различных ID пользователей
и определяет результат по сохранённым реакциям:

- при отсутствии взаимных лайков возвращается waiting_for_like;
- при взаимных лайках создаётся и сохраняется мэтч — match_created;
- существующий мэтч повторно не сохраняется — match_already_exists.

Реакции имеют направление. Мэтч является общей связью:
пары u1–u10 и u10–u1 обозначают один мэтч.
Существующий мэтч подтверждает ранее состоявшиеся взаимные лайки.

Service.FullProfile выдаёт полный профиль только при наличии
сохранённого мэтча. Доступ предоставляется обоим пользователям.

Реализация включает бизнес-функцию Decide, Service, интерфейс
DataSource и in-memory хранилище Interactions.
Ошибки источника возвращаются отдельно от бизнес-результата;
при оборачивании через %w сохраняется причина ошибки.

Запуск демонстрации: `go run ./cmd/matching-demo`.

Проверки: `go test ./...` и `go vet ./...`.

## Подбор по общим интересам

Пакет `internal/discovery/interests` реализует подбор активных пользователей,
у которых с текущим пользователем совпадает хотя бы один фильм, музыкальный
интерес или книга.

Правила контракта:

- текущий пользователь исключается из результата;
- неактивные анкеты исключаются;
- пользователи без общих интересов исключаются;
- повторяющиеся интересы не создают дубликаты;
- порядок кандидатов сохраняется;
- результат содержит только ID кандидата и общие интересы, без имени и фотографии;
- отсутствие подходящих кандидатов возвращается как корректный пустой список;
- ошибки источника данных возвращаются отдельно от пустого результата.

Реализация разделена на чистую бизнес-функцию, Service, интерфейс источника
профилей и in-memory источник данных.

## Подбор доступных кандидатов

Пакет `internal/discovery/available` формирует список кандидатов, которых ещё
можно показать текущему пользователю.

Из результата исключаются:

- сам пользователь;
- неактивные анкеты;
- заблокированные пользователи;
- уже просмотренные анкеты;
- пользователи, которым уже поставили лайк или дизлайк.

Если доступных кандидатов нет, возвращается пустой список без ошибки. Service
получает профили и ограничения через интерфейсы, а правила отбора находятся в
отдельной функции.

## Выдача кандидатов — ЛР3

`GET /v1/me/discovery` → `DiscoveryService.Discover` → правила подбора из ЛР1,
фильтр и пагинация. Автор @klarty-n. Запрос требует `X-Demo-User` и пустое тело

- `interest` необязателен. Точное совпадение среди общих фильмов, музыки или книг
  Пробелы по краям удаляются, регистр сохраняется, пустое значение даёт `400`
- `limit` от 1 до 50, по умолчанию 20. `offset` от 0, по умолчанию 0
  Оба параметра целые. Фильтр и исключения, включая исходящие лайки,
  применяются до пагинации. Порядок профилей сохраняется

Неизвестные, повторённые и некорректные параметры дают `400 invalid_query`
Ответ `200` содержит только анонимные карточки. Пустая страница даёт `items: []`

```json
{"items":[{"candidate_id":"u6","common_movies":["Dune"],"common_music":[],"common_books":[]}],"limit":1,"offset":0}
```

Ошибки имеют поля `code` и `message`. Коды `invalid_query`, `invalid_body` и
`invalid_demo_user` дают `400`, `profile_not_found` — `404`, `internal_error` — `500`

Команды для общего сервера с чистым состоянием и четырьмя кандидатами `u6`,
`u2`, `u5`, `u4` для `u1` с общим фильмом `Dune`. Укажи адрес сервера в `base`

```bash
base=http://localhost:8080
curl -i -H 'X-Demo-User: u1' "$base/v1/me/discovery?interest=Dune&limit=2&offset=0" # 200, u6 и u2
curl -i -H 'X-Demo-User: u1' "$base/v1/me/discovery?interest=Dune&limit=2&offset=2" # 200, u5 и u4
curl -i -H 'X-Demo-User: u1' "$base/v1/me/discovery?interest=Dune&limit=2&offset=4" # 200, items: []
curl -i -H 'X-Demo-User: u1' "$base/v1/me/discovery?limit=0" # 400, invalid_query
curl -i -X PUT -H 'X-Demo-User: u1' "$base/v1/me/likes/u6" # 200, changed: true
curl -i -H 'X-Demo-User: u1' "$base/v1/me/discovery?interest=Dune&limit=2&offset=0" # 200, u2 и u5
```

## Обработка лайка — ЛР2

Исполнитель: @klarty-n

`internal/application.Service` получает `LikeChecker`, `PairStore` и
`DecideLikeFunc` через конструктор. Метод `Like(actorID, targetID)` сначала
проверяет допуск, затем создаёт канонический `domain.PairKey` и загружает
`domain.PairState`. Если пара ещё не сохранена (`found=false`), используется
нулевое состояние

После вызова `DecideLikeFunc` сервис сохраняет новое состояние ровно один раз
при `Changed=true`. При `Changed=false` запись не выполняется. Успешный
результат изменения возвращается только после успешного `Save`

При отказе проверки сервис возвращает `LikeDeniedError` с причиной отказа
При технической ошибке `Check`, `Load`, `DecideLikeFunc` или `Save` результат
равен `domain.LikeDecision{}`, а исходная ошибка доступна через `errors.Is`

Тесты в `internal/application/service_test.go` используют fake-зависимости:
проверяют обычный Like и канонический ключ, отсутствие пары, повтор без `Save`,
отказ допуска, ошибки `Load` и `Save`, а также успешный повтор после устранения
ошибки сохранения. Запуск: `go test ./internal/application`

Чистая функция `matching.DecideLike` вычисляет новое состояние пары и признаки
`Changed`, `Matched`, `MatchedNow`. Ответный Like создаёт взаимность с
`MatchedNow=true`, а повторы возвращают `Changed=false` и `MatchedNow=false`.
Функция не обращается к хранилищам и не изменяет входное состояние.

## Хранение состояния пары — ЛР2

Исполнитель: @kmradished. Задача: #14.

Реализованы два адаптера `application.PairStore`:

- `memory.PairStore` хранит состояния в map по ключу `domain.PairKey`;
- `jsonpairs.PairStore` хранит JSON-байты: `Save` выполняет `json.Marshal`,
  `Load` — `json.Unmarshal`.

Отсутствующая пара возвращает `found=false` без ошибки. Повторный `Save`
полностью заменяет состояние. Разные пары независимы. Невалидный ключ
возвращает `domain.ErrInvalidPair` без изменения сохранённых данных.

Оба адаптера проходят общий набор тестов `internal/storecontract.Check`.

## Сквозной тест — ЛР2

`TestScenario` в `internal/integration/scenario_test.go` объединяет реальные
`application.Service`, `likes.Service`, `matching.DecideLike` и memory-хранилища.

Проверяется последовательность:

- первый Like сохраняет состояние;
- повторный Like не вызывает новый `Save`;
- ответный Like создаёт взаимность с `MatchedNow=true`;
- повтор после взаимности не вызывает новый `Save` и возвращает `MatchedNow=false`.

После каждого шага проверяются сохранённое состояние пары
и количество вызовов `Save`: 1, 1, 2, 2.

## Запуск

Контракты A и C:

```bash
go run ./cmd/demo
```

Контракт B:

```bash
go run ./cmd/available-demo
```

Контракт D:

```bash
go run ./cmd/matching-demo
```

## Тесты

```bash
test -z "$(gofmt -l .)"
go build ./...
go test -count=1 ./...
go vet ./...
go test -race -count=1 ./...
```

Отдельный запуск сквозного теста:

```bash
go test -count=1 ./internal/integration -run TestScenario -v
```

Сквозной HTTP-сценарий, отказы зависимости и отмена клиентского запроса:

```bash
go test -count=1 ./cmd/server -run TestHTTP -v
```

Два application-сервиса на одном store: 64 одновременных Like с повторами и
встречными реакциями дают две записи и ровно один `MatchedNow`:

```bash
go test -race -count=1 ./internal/integration -run TestConcurrentLikesAcrossServices -v
```

Ожидание активного запроса при Shutdown, принудительное закрытие после grace
и задержанное тело запроса проверяются без Sleep, с каналами и watchdog:

```bash
go test -count=1 ./internal/webserver -run 'TestRunShutdown|TestServerLimitsDelayedRequestBody' -v
```

CI запускает форматирование, сборку, тесты, vet и race:
[Go CI](https://github.com/kmradished/GOsapiens/actions/workflows/go.yml).

## ЛР2: допуск Like - Полина

Вызывайте `likes.Service.Check(ctx, actorID, targetID)` для проверки допуска:
лайк себе, отсутствующий или неактивный профиль и блокировка в любую сторону
возвращают отказ. Повторный Like проходит без проверки `HasReaction`;
успешный no-op без новой записи определяет application-слой.
Отсутствующий профиль обозначается `domain.ErrProfileNotFound`,
причины технических ошибок доступны через `errors.Is`

Проверка: `go test ./internal/likes ./internal/memory`

## ЛР3 Полина: локальный Profile API

Запустите зависимость отдельным процессом:

```bash
go run ./cmd/profile-api
```

`GET /profiles/u1` возвращает `{"id":"u1","active":true}`. Оба поля обязательны.
Активные профили — `u1`, `u2`, `u4`, `u5`, `u6`, `u7`. Профиль `u3` неактивен
Неизвестный ID даёт 404

Режим можно задать флагом `-mode` при запуске или переключить на работающем сервере:

```bash
curl -i -X PUT http://127.0.0.1:8081/_mode/slow
curl -i http://127.0.0.1:8081/profiles/u1
curl -i -X PUT http://127.0.0.1:8081/_mode/ok
```

| Режим | Ответ Profile API |
| --- | --- |
| `ok` | Профиль из фикстуры |
| `missing` | 404 |
| `error` | 500 |
| `slow` | Задержка с учётом отмены запроса |
| `large` | JSON больше лимита клиента |

Флаги сервера по умолчанию — `-addr 127.0.0.1:8081`, `-mode ok`,
`-slow-delay 2s`, `-large-bytes 8192`

В `cmd/server` в `profileapi.NewClient` передаются настроенный base URL,
общий `*http.Client` с таймаутом `600ms` и лимит `4096` байт.
Клиент используется в `likes.NewService` как источник профилей.
`Check` получает контекст команды с общим бюджетом `700ms`.
Ошибка `domain.ErrProfileNotFound` превращается в отказ `profile_not_found`
Технические ошибки распознаются через `errors.Is(err, profileapi.ErrDependency)`
Причина таймаута или отмены доступна через `errors.Is` и `errors.As`

## Issue, PR и review — ЛР3

| Участница | Issue | PR | Review |
| --- | --- | --- | --- |
| Полина | [#22](https://github.com/kmradished/GOsapiens/issues/22) | [#26](https://github.com/kmradished/GOsapiens/pull/26) | [Даша](https://github.com/kmradished/GOsapiens/pull/26#pullrequestreview-5830854295) |
| Арина | [#23](https://github.com/kmradished/GOsapiens/issues/23) | [#21](https://github.com/kmradished/GOsapiens/pull/21) | [Полина](https://github.com/kmradished/GOsapiens/pull/21#pullrequestreview-5831806415) |
| Даша | [#24](https://github.com/kmradished/GOsapiens/issues/24) | [#28](https://github.com/kmradished/GOsapiens/pull/28) | [Марго](https://github.com/kmradished/GOsapiens/pull/28#pullrequestreview-5827013696) |
| Марго | [#25](https://github.com/kmradished/GOsapiens/issues/25) | [#27 — CI](https://github.com/kmradished/GOsapiens/pull/27), [#29 — store и HTTP-обвязка](https://github.com/kmradished/GOsapiens/pull/29) | [Арина](https://github.com/kmradished/GOsapiens/pull/29#pullrequestreview-5831473166) |

При сдаче команда указывает точный commit итоговой сборки и ссылку на его
успешный CI. Текущий commit можно узнать командой `git rev-parse HEAD`.
## ЛР5–6: клиент ranking и сценарий LinkUp — Арина

Исполнитель: @arina280607-cell.
Задача: [#43](https://github.com/kmradished/GOsapiens/issues/43).
Ревью: Полина (@polisha067).

### Клиент ranking

Пакет `internal/rankingclient` реализует переиспользуемый gRPC-клиент.

`NewGRPC(target, timeout)` создаёт одно соединение. Все вызовы `Rank`
используют его повторно, включая конкурентные запросы. Создание клиента
не подтверждает доступность сервиса: подключение происходит при RPC.
Общая сборка закрывает клиент через `Close` после завершения обработчиков.

Кандидат содержит ID и три неотрицательных счётчика общих интересов.
Имена, описания и фотографии в ranking не передаются.
Сервис ranking принимает до 100 кандидатов; окно ограничивает вызывающий
сервис рекомендаций.

Deadline RPC ограничен timeout клиента и оставшимся временем входного
контекста. Отмена и истечение срока входного запроса возвращаются как
ошибка и не превращаются в fallback.

Ответ должен быть точной перестановкой исходных ID. Неизвестный,
повторный, пропущенный или лишний ID считается повреждённым ответом.

При ошибке RPC, его локальном таймауте или повреждённом ответе клиент
возвращает локальную сортировку с `Fallback=true`: сумма трёх счётчиков
по убыванию, затем ID по возрастанию. Сумма вычисляется через int64.

При fallback внутреннее поле `Result.FallbackCause` сохраняет причину для
логирования вызывающим кодом. Исходная ошибка доступна через `errors.Is`
и `errors.As`; повреждённый ответ определяется через `ErrInvalidResponse`.
Поле исключено из JSON. Успешный fallback возвращает nil в качестве ошибки
метода `Rank`. Общий deadline проверяется также по времени, чтобы истёкший
входной запрос не превращался в fallback при задержке таймера контекста.

`Partial` не входит в результат клиента. Полноту признаков определяет
сервис рекомендаций независимо от использования fallback.

### Предметная область и потребители

| Сущность | Связь и хранение |
| --- | --- |
| Профиль | Пользователь с ID; данные и version находятся в profiles |
| Реакция Like | Направленная реакция между двумя профилями; флаги в pairs |
| Пара | Канонический ключ двух пользователей через domain.NewPairKey |
| Мэтч | Единственная запись matches на пару; active отражает взаимность без блокировок |
| Блокировка | Направленный запрет в pairs; запрещает Like в обе стороны |
| Рекомендация | Производная анонимная карточка после исключений и ранжирования |

Профили связаны реакциями и блокировками. Реакции образуют состояние пары,
а мэтч принадлежит этой паре. Рекомендации используют профили и актуальные
ограничения, но сами не создают реакции или мэтчи.

Потребители: HTTP-клиент первого пользователя, HTTP-клиент второго
пользователя, backend рекомендаций как клиент ranking и разработчик
или проверяющий, запускающий команду LinkUp.

### Пользовательские сценарии

| Сценарий | Ожидаемый результат |
| --- | --- |
| Рекомендация → первый Like → повтор | Первая команда меняет состояние; повтор не меняет данные; кандидат исчезает из выдачи |
| Встречный Like → чтение | Создаётся один мэтч; обе стороны читают matched=true |
| Отзыв → повтор → новый Like | Встречная реакция сохраняется; мэтч деактивируется и затем активируется без второй записи |
| Блокировка после мэтча | Реакции сохраняются, мэтч неактивен, Like запрещён в обе стороны |
| Устаревшая рекомендация | Второй пользователь блокирует взаимодействие; последующий Like получает 403 без изменения пары |
| Отказ Profile API → восстановление | Ошибка не сохраняет реакцию; после восстановления Like снова работает |

### Команда проверки

Команда из корня проекта:

```powershell
go run ./cmd/linkup-check
```

Она берёт ID кандидатов из HTTP-ответов и проверяет ответы API,
состояние PostgreSQL и отсутствие лишних записей.

Проверяются:

- рекомендации и обычный discovery;
- первый Like, повтор, взаимность и чтение с обеих сторон;
- отзыв, повтор отзыва и повторная активация той же записи мэтча;
- блокировка, повтор и запрет Like в обоих направлениях;
- устаревшая рекомендация и отсутствие эффекта отклонённого Like;
- неверные заголовок, ID, query и body;
- Like себе, отсутствующему и неактивному профилю;
- запрет чтения и изменения чужого профиля;
- режимы Profile API ok, missing, error, slow и large;
- успешный Like после восстановления Profile API.

При расхождении со статусом, JSON или состоянием БД команда завершается
с ненулевым кодом. В выводе сохраняются серверные request ID.
Profile API возвращается в режим ok и при ошибке проверки; ошибка
восстановления режима также приводит к неуспеху команды.

Чтение БД выполняется отдельным соединением в режиме read-only.
После повторов, GET и отклонённых команд сравниваются состояния и xmin
строк pairs/matches. Количество записей matches проверяется отдельно
от количества активных мэтчей.

### Предусловия полного запуска

Нужны запущенные backend с маршрутом рекомендаций, PostgreSQL,
ranking и Profile API. DATABASE_URL проверяющей команды должен указывать
на ту же БД, что и backend.

Используются учебные фикстуры из sql/reset.sql и internal/demodata.
Для u1 нужны минимум три подходящих кандидата без прежних реакций:
два для основного сценария и один для проверки восстановления Profile API.
Профиль u3 должен оставаться неактивным.

Подготовка БД и восстановление учебных фикстур описаны в разделе
«PostgreSQL для ЛР4». Проверяющая команда сама не выполняет reset.

Ожидаемый сценарием ответ рекомендаций содержит items, limit, offset,
fallback и partial. Карточки содержат candidate_id и анонимные признаки.
Для обычного прогона ожидаются fallback=false и partial=false.
Этот DTO необходимо сверить с реализацией рекомендаций при интеграции.

На подготовленном стенде в PowerShell:

```powershell
$env:DATABASE_URL = "postgres://gosapiens:gosapiens@127.0.0.1:55432/gosapiens?sslmode=disable"
$env:APP_URL = "http://127.0.0.1:8080"
$env:PROFILE_URL = "http://127.0.0.1:8081"

$report = Join-Path $env:TEMP "gosapiens-linkup-report.json"

go run ./cmd/linkup-check -report $report
```

Ожидаются завершение с кодом 0, сообщение `LinkUp passed` и JSON-отчёт
с выбранными ID и конечными снимками двух пар.

### Сохранность результата

После успешного основного прогона пересоздаётся только backend.
БД и фикстуры при этом не сбрасываются.

```powershell
go run ./cmd/linkup-check -verify-saved -report $report
```

Для второго экземпляра backend с той же БД:

```powershell
go run ./cmd/linkup-check -verify-saved -report $report -app-url http://127.0.0.1:8082
```

Ожидаются код 0 и сообщение `Checkpoint verified`.
Режим выполняет только чтение: сравнивает сохранённые состояния и версии
строк, проверяет GET пары с обеих сторон и отсутствие заблокированных
кандидатов в обеих выдачах.

### Проверки и фактические результаты

Локальные результаты на 05.12.2026:

| Проверка | Результат |
| --- | --- |
| go test -count=1 ./... | PASS |
| go vet ./... | Без замечаний |
| go test -race -count=1 ./internal/rankingclient | PASS |
| go test -race -count=1 ./internal/linkupcheck | PASS |
| go test -race -tags=dbintegration -count=1 ./internal/postgres -v | PASS |
| Полный основной сценарий в TestLinkupScenarioWithPostgresAndHTTP | PASS |
| Режимы Profile API и восстановление после ошибки проверки | PASS |
| Полный запуск на общей сборке ЛР5–6 | Ожидает интеграции |
| Пересоздание реального backend и проверка второго экземпляра | Ожидает общего стенда |
| Инцидент с сопоставлением HTTP, readiness и лога | Ожидает общей инфраструктуры |

В RPC-тестах используется настоящий gRPC через bufconn.
В интеграционных тестах LinkUp HTTP, Profile API и PostgreSQL настоящие,
а рекомендации заменены тестовым обработчиком на основе discovery.
Эти тесты не подтверждают работу реализации рекомендаций Даши или
фактическое пересоздание процесса backend.

Команды повторной проверки:

```powershell
go test -count=1 ./...
go vet ./...
go test -race -count=1 ./internal/rankingclient ./internal/linkupcheck

$env:TEST_DATABASE_URL = "postgres://gosapiens:gosapiens@127.0.0.1:55432/gosapiens?sslmode=disable"
go test -race -tags=dbintegration -count=1 ./internal/postgres -v
```

### Сохранённые проверки ЛР1–4

Обычный `go test ./...` сохраняет проверки правил подбора, допуска Like,
чистой DecideLike, application-сценариев и HTTP-контрактов.

Проверки PostgreSQL включают:

| Контракт | Существующие тесты |
| --- | --- |
| Откат с сохранением прежней реакции | [TestLikeRollbackPreservesReciprocalLike](internal/postgres/likes_rollback_test.go) |
| Одновременные встречные Like и повторы | [TestLikeConcurrentOppositeAndRepeats](internal/postgres/likes_concurrent_test.go) |
| Оба порядка Like/Block | [TestConcurrentLikeBlockBothOrders](internal/postgres/blocks_like_test.go) |
| Оба порядка Like/Unlike | [TestConcurrentLikeUnlikeBothOrders](internal/postgres/unlike_like_test.go) |
| Версии профиля и конкурирующие правки | [Тесты профилей](internal/postgres/profiles_test.go) |
| Повторная активация прежнего мэтча | [TestLikeReactivatesMatch](internal/postgres/likes_rules_test.go) |
| Чтение без записи | [Тесты PairMatched](internal/postgres/pairs_test.go) |

После подключения частей команды дополнительно выполняются отказ и
восстановление ranking, проверка readiness, пересоздание backend без seed
и сопоставление одного инцидента по request ID. Их фактические результаты,
итоговый commit, CI и ссылки на PR/review фиксируются после общего прогона.
