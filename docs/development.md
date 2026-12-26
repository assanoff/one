# Разработка one

Нужны Go 1.27, git и make. Платформа 1С для сборки и тестов не нужна.

```sh
make build      # bin\one.exe
make install    # go install в GOBIN
make test
make check      # формат, vet, линтер, тесты: всё, что должен пройти коммит
```

| Каталог | Что в нём |
|---|---|
| `cmd/` | команды, вывод, коды возврата |
| `config/` | настройки, проекты, выбор базы |
| `project/` | проект: `deploy`, `release`, проверка модулей, роли |
| `prod/` | `init` и `pull`: сверка с `.cf` рабочей базы |
| `platform/` | запуск `1cv8.exe`, служебные базы |
| `data/`, `mcpserver/` | данные через COM и MCP |
| `ib/`, `ext/` | файловые базы, расширения |
| `agent/`, `cluster/` | агент и кластер через `rac` |
| `git/` | вызовы git |

Интерфейс команд следует [CLI Style](https://cli.style/). Новая команда или флаг попадает в
[commands.md](commands.md) и на страницу своей темы, новый файл или каталог – в [files.md](files.md).

## Выпуск версии

Версия – тег `vX.Y.Z`, его ставит [rel](https://pkg.go.dev/github.com/assanoff/cmd/rel) по
сообщениям коммитов:

```sh
rel changes          # коммиты после последней версии
rel --dry-run auto   # все проверки, ничего не меняя
rel auto             # тег и push
```

Подробно: [CLAUDE.md](../CLAUDE.md).
