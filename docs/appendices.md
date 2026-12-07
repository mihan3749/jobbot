# Приложения

## Диаграммы

- Функциональные модели [AS-IS](diagrams/as-is.svg) и [TO-BE](diagrams/to-be.svg)
- Диаграммы [прецедентов](diagrams/use-cases.svg) и [компонентов](diagrams/components.svg)
- Диаграммы последовательностей [поиска](diagrams/sequence-search.svg) и [сбора и уведомлений](diagrams/sequence-collection.svg)
- Модели базы данных IDEF1X [логическая](diagrams/database-logical.svg) и [физическая](diagrams/database-physical.svg)

## Примеры и код

- [Учебное резюме](examples/demo-resume.txt)
- [Набор учебных вакансий](../collector/sources/demo.json)
- [SQL-фильтрация](../internal/store/candidates.sql), [сохранение вакансии](../collector/storage.py) и [отправка уведомлений](../internal/app/matching.go)
- [Промпты Go](../internal/llm/prompts) и [промпт сборщика](../collector/sources/telegram_prompt.txt)

## Фиксация результатов

- [Развёртывание и количество вакансий](evidence/deployment.png)
- [Результаты тестов Go и Python](evidence/tests.png)

Скриншоты показывают фактический терминальный вывод. Персональные данные и секреты на них отсутствуют.
