# JobBot

Курсовой проект по поиску и интеллектуальному подбору вакансий. Пользователь задаёт критерии и при желании загружает резюме в Telegram. Сборщик сохраняет вакансии в PostgreSQL. Бот фильтрует каталог в SQL, оценивает подходящие вакансии через OpenRouter и отправляет уведомления по подписке.

## Запуск

Создайте бота через @BotFather. Если своего файла .env ещё нет, скопируйте .env.example в .env. Заполните BOT_TOKEN, OPENROUTER_API_KEY и MODEL. Запустите из корня проекта.

```sh
docker compose up -d --build
docker compose ps -a
docker compose logs -f bot collector
```

В Telegram отправьте боту /start, затем «Ищу backend-разработку на Go» и /search. Настройка Telegram-каналов, запуск без OpenRouter и действия для демонстрации описаны в [инструкции по эксплуатации](docs/deployment.md).

## Структура

| Путь | Назначение |
|---|---|
| [cmd/jobbot](cmd/jobbot) | Точка входа Go, запуск бота и миграций |
| [internal/app](internal/app) | Telegram-диалог, выдача, подбор и уведомления |
| [internal/store](internal/store) | SQL, миграции и работа с PostgreSQL |
| [internal/llm](internal/llm) | OpenRouter, промпты и учебная оценка |
| [internal/resume](internal/resume) | Извлечение текста из резюме и удаление типовых контактов |
| [internal/telegram](internal/telegram) | Клиент Telegram Bot API |
| [collector](collector) | Сборщик Python и независимые адаптеры |
| [config/jobbot.json](config/jobbot.json) | Источники, интервалы, лимиты и порог уведомлений |
| [tests](tests) | Автоматизированные проверки сборщика |

## Материалы курсовой

- [План и статус](PLAN.md), [анализ требований](docs/requirements.md), [предметная область](docs/domain-analysis.md) и [аналоги](docs/alternatives.md)
- [Архитектура](docs/architecture.md), [модели базы данных](docs/database.md), [диаграммы](docs/diagrams) и [алгоритмы](docs/algorithms.md)
- [Тесты и фактические результаты](docs/testing.md), [метрики](docs/metrics.md), [источники](docs/references.md) и [приложения](docs/appendices.md)
- [Инструкция администратора](docs/deployment.md) и [руководство пользователя](docs/user-guide.md)
