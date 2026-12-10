# Инструкция администратора

Потребуются Docker с Docker Compose и доступ к Telegram. Для обычного режима также нужны OpenRouter и доступ к источникам, выбранным в конфигурации.

## Первоначальная настройка

1. В Telegram откройте [BotFather](https://t.me/BotFather), выполните /newbot и сохраните полученный токен в BOT_TOKEN. Откройте личный чат с новым ботом.
2. Если файла .env ещё нет, скопируйте .env.example. Заполните OPENROUTER_API_KEY и MODEL. MODEL содержит идентификатор модели из каталога OpenRouter. Выберите пароль локальной PostgreSQL в POSTGRES_PASSWORD при первом развёртывании.
3. Проверьте список источников в config/jobbot.json. Поле `enabled` включает сбор. У hh.ru и Хабр Карьеры `par_page` задаёт размер страницы, а `page` — максимальное количество страниц с начала выдачи. Оба источника принимают `query`, hh.ru также принимает код региона `area`. Для hh.ru задайте `HH_ACCESS_TOKEN` и укажите имя приложения и контактную почту в `HH_USER_AGENT`.
4. Для Telegram-каналов создайте на my.telegram.org приложение в API development tools. Запишите TELEGRAM_API_ID и TELEGRAM_API_HASH. Укажите каждое публичное имя отдельным элементом `channels`. Пример списка — `["devjobs", "geekjobs"]`. Если сбор каналов не нужен, выключите этот источник через enabled.
5. Поместите авторизованную сессию в tg/account.session. Для другого имени укажите путь внутри контейнера с префиксом tg/ в TELEGRAM_SESSION. Для создания сессии выполните интерактивную команду ниже и введите телефон, код и при необходимости пароль двухфакторной аутентификации в терминале.

```sh
mkdir -p tg
docker compose build collector
docker compose run --rm --no-deps --user "$(id -u):$(id -g)" \
  --entrypoint python collector -m collector.authorize
```

Файл .env и каталог tg/ исключены из исходников и контекста сборки. Удерживайте один процесс с этой Telethon-сессией. Сессия предназначена для чтения настроенных публичных каналов. 
[Bot API](https://core.telegram.org/bots/api) · [Параметры Telegram API](https://core.telegram.org/api/obtaining_api_id) · [Telethon](https://docs.telethon.dev/en/stable/basic/signing-in.html) · [OpenRouter](https://openrouter.ai/docs/api/api-reference/chat/create-a-chat-completion)

| Источник | Размер страницы | Число страниц или сообщений за проход |
|---|---|---|
| hh.ru | `par_page` от 1 до 100 | `page: 0` обходит все доступные страницы в пределах первых 2 000 позиций. Положительное значение ограничивает число страниц |
| Хабр Карьера | `par_page` от 1 до 50 | `page` от 1 |
| Telegram | | `limit` последних сообщений на канал |

Для нескольких запросов к одной площадке добавьте отдельную запись в `sources` для каждого `query`. Одинаковый `code` объединяет вакансии и проверку повторов по идентификатору. Поля `par_page` и `page` задаются для каждой записи. При переносе предыдущей конфигурации замените `limit` на `par_page` у hh.ru и Хабр Карьеры и добавьте `page`. Уже собранные вакансии остаются в базе. [Поиск вакансий hh.ru](https://api.hh.ru/openapi/redoc#tag/Poisk-vakansij/operation/get-vacancies)

## Запуск, миграции и проверка

```sh
docker compose up -d --build
docker compose ps -a
docker compose logs --tail=30 bot collector
```

Сервис migrate ждёт готовности PostgreSQL, применяет SQL из internal/store/migrations и завершается с кодом 0. Затем запускаются bot и collector. PostgreSQL хранит данные в томе db_data. Для ручного запуска миграций используйте docker compose run --rm migrate. Остановка через docker compose down сохраняет том. Новые значения env вступают в силу после пересоздания контейнеров; изменения файла конфигурации считываются при запуске процессов.

Для проверки отдельного адаптера остановите текущий сборщик, выполните один проход и снова запустите его. Ниже приведена команда для адаптера Хабр Карьеры.

```sh
docker compose stop collector
docker compose run --rm collector --once --source habr
docker compose start collector
```

Если HeadHunter возвращает 403, проверьте действующий доступ приложения к официальному API. Сборщик фиксирует отказ и продолжает цикл. При ошибке Telegram-каналов проверьте сессию, параметры API и доступ к MTProto. При ошибке бота проверьте BOT_TOKEN, доступ к api.telegram.org и убедитесь, что токен обслуживает один процесс long polling. Опциональный llm_json_mode можно включить для модели с поддержкой формата json_object. Лимит генерации определяют OpenRouter и поставщик модели. Время ожидания запроса задаёт llm_timeout_seconds.

## Демонстрация

JOBBOT_MODE=demo использует учебные вакансии и реальную модель OpenRouter. JOBBOT_MODE=demo-offline использует те же вакансии и локальные правила для типовых запросов о Go, Python и frontend. В обоих режимах Telegram работает через реальный Bot API. Уведомления в базе относятся к той же установке, поэтому для демонстрации используется отдельный Compose-проект.

С тем же токеном сначала остановите живого бота, затем запустите демонстрационный проект. Можно использовать отдельного демонстрационного бота, не останавливая основной.

```sh
docker compose stop bot
JOBBOT_MODE=demo-offline docker compose -p jobbot-demo up -d --build
JOBBOT_MODE=demo-offline docker compose -p jobbot-demo logs --tail=30 bot collector
```

Отправьте /start и «Ищу backend на Go. Опыт 1 год, от 120 тысяч рублей, удалённо». После /search откройте вторую страницу и карточку вакансии. Для резюме используйте [учебный файл](examples/demo-resume.txt). Кнопки примеров ведут на example.com.

Включите уведомления через /subscriptions. Затем добавьте одну новую учебную вакансию и подождите до следующего прохода бота, по умолчанию 30 секунд. Повтор команды использует тот же идентификатор вакансии.

```sh
JOBBOT_MODE=demo-offline docker compose -p jobbot-demo run --rm collector --once --demo-extra
```

Дополнительная вакансия сохраняется в томе демонстрационного проекта. Для повторной защиты выберите новый Compose-проект, если нужен новый экземпляр учебной базы.

```sh
docker compose -p jobbot-demo down
docker compose start bot
```
