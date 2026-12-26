# config: где какие настройки

| Файл | Где лежит | Что в нём |
|---|---|---|
| `config.yaml` | `~/.config/one/config.yaml`, иначе `--config` или `$ONE_CONFIG` | каталоги, базы, проекты, агенты |
| `.env` | корень проекта, в git не попадает | вход в базу проекта `X-one` |
| `.mcp.json` | корень каталога, где работает ИИ-клиент | какие базы ему доступны, пример – [mcp](../mcp/) |
| `agent.yaml` | сервер 1С, `C:\ProgramData\one\agent.yaml` | адрес агента, кому он отвечает, его базы |
| `users.yaml` | там же | пользователи агента; меняет только `one agent user` |

Здесь лежит [config.yaml](config.yaml) со всеми рабочими ключами, `agent.yaml` – в примере
[agent](../agent/). Это справочники: в свой файл берите только то, что нужно. Опечатку в имени ключа
`config.yaml` one не заметит, поэтому сверяйтесь с `config view`; в `agent.yaml` она – ошибка.

Проверить (из этого каталога):

```sh
one --config config.yaml config view            # что прочитано
one --config config.yaml base list              # базы и откуда они взяты
```

Все ключи, в том числе `.env` проекта, описаны в [docs/settings.md](../../docs/settings.md), остальные
файлы one – в [docs/files.md](../../docs/files.md).

Порядок: флаг, переменная окружения `ONE_…`, `config.yaml`, умолчание. Если `X-one` описана в
`bases`, вход и путь берутся оттуда, а не из `.env`. Логи и служебные базы one – не настройки:
`.one\` в проекте и `%LOCALAPPDATA%\one`.
