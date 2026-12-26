# config: где какие настройки

| Файл | Где лежит | Что в нём |
|---|---|---|
| `config.yaml` | `~/.config/one/config.yaml`, иначе `--config` или `$ONE_CONFIG` | каталоги, базы, проекты, агенты |
| `.env` | корень проекта, в git не попадает | вход в базу проекта `X-one` |
| `.mcp.json` | корень каталога, где работает ИИ-клиент | какие базы ему доступны, пример – [mcp](../mcp/) |
| `agent.yaml` | сервер 1С, `C:\ProgramData\one\agent.yaml` | адрес агента, кому он отвечает, его базы |
| `users.yaml` | там же | пользователи агента; меняет только `one agent user` |

Здесь лежат [config.yaml](config.yaml) и [agent.yaml](agent.yaml) со всеми рабочими ключами. Это
справочник: в свой файл берите только то, что нужно. Опечатку в имени ключа `config.yaml` one не
заметит, поэтому сверяйтесь с `config view`; в `agent.yaml` она – ошибка.

Проверить их (из этого каталога):

```sh
one --config config.yaml config view            # что прочитано
one --config config.yaml base list              # базы и откуда они взяты
mkdir -p C:/1C/agent-try && cp agent.yaml C:/1C/agent-try/
one agent status --agent-dir C:/1C/agent-try    # адрес и базы
```

В ответе `agent status` будут «не отвечает» и ошибка fingerprint: агент здесь не запущен, и сертификата
у него нет. Базы при этом перечислены – файл прочитан.

Все ключи, в том числе `.env` проекта, описаны в [docs/settings.md](../../docs/settings.md), остальные
файлы one – в [docs/files.md](../../docs/files.md).

Порядок: флаг, переменная окружения `ONE_…`, `config.yaml`, умолчание. Если `X-one` описана в
`bases`, вход и путь берутся оттуда, а не из `.env`. Логи и служебные базы one – не настройки:
`.one\` в проекте и `%LOCALAPPDATA%\one`.
